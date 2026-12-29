# 数据库连接、查询与事务

[开发者手册](../README.md) · [数据库迁移](migrations.md) · [ORM 模型](orm.md) · [缓存](cache.md)

`database/sql` 负责连接池。框架的 `database.Repository` 用显式列映射构建参数化查询，`data.Within` 管理事务和提交后的回调。需要软删除、变更追踪或模型事件时，在仓储上再创建 `orm.Model`。

## 准备商品应用

下面四篇数据访问示例使用同一个应用 `example.com/inventory`。`--with cache` 同时生成 MySQL 和 Redis 的连接配置。只使用数据库时改为 `--with orm`，可跳过缓存章节。

~~~bash
hf new --preset minimal --with cache inventory example.com/inventory
cd inventory
hf make model Product products id:uint64,category_id:uint64,title:string,deleted_at:nulltime
~~~

在 `config/local.json` 中合并[本地配置](../core/config.md)。下面假设本机已有独立的 `inventory` 数据库，开发账号可在该库建表，Redis 监听回环地址。按实际环境调整账号和端口，密码不要写入版本库。

~~~json
{
  "database": {"dsn": "shop@tcp(127.0.0.1:3306)/inventory?parseTime=true&loc=UTC"},
  "redis": {"addr": "127.0.0.1:6379", "prefix": "inventory_local"}
}
~~~

连接串中的 `parseTime=true` 用于扫描 `deleted_at`。`loc=UTC` 设置驱动解析时间时使用的时区，数据库会话时区也应与应用约定一致。示例使用 `local` 环境，必要时可在当前终端设置 `export HF_ENV=local`。

先按[数据库迁移](migrations.md)建立 `products` 表，再运行本页的应用命令。模板自带的 `catalog migrate` 用于准备另一张表 `hf_catalog`。若要使用模板的 `/readyz`，还需单独初始化它。

## 查询与分页

生成的 `models/product_model.go` 提供 `models.Product`、`ProductModel()` 和 `ProductRepository()`。创建 `modules/app/products.go`，加入商品列表命令。

~~~go
package app

import (
    "context"
    "database/sql"
    "fmt"

    "example.com/inventory/models"
    "github.com/hyperf/hf/src/database"
)

//hyperf:command products list
func ListProducts(ctx context.Context, _ []string, db *sql.DB) (string, error) {
    repo, err := models.ProductRepository()
    if err != nil {
        return "", err
    }
    q := database.Query{}.
        Where("deleted_at", "=", nil).
        WhereIn("category_id", 7, 8).
        OrderBy("title", false).
        Page(20, 0)
    rows, total, err := repo.Paginate(ctx, db, q)
    if err != nil {
        return "", err
    }
    return fmt.Sprintf("total=%d rows=%v", total, rows), nil
}
~~~

执行 `hf generate .` 和 `go run . products list`。新表返回 `total=0 rows=[]`。使用[模型示例](orm.md)写入商品后，可再次运行查看标题。直接查询仓储需要显式排除已软删除的行。

| 方法 | 约定 |
| --- | --- |
| `repo.Find(ctx, db, id)` | 根据单列主键读取，未命中用 `errors.Is(err, sql.ErrNoRows)` 判断 |
| `Where` 与 `WhereIn` | 多个条件取交集。支持 `=`、`!=`、`<`、`<=`、`>`、`>=`。与 `nil` 判等生成 `IS NULL`，空的 `WhereIn` 匹配零行 |
| `OrderBy(column, descending)` | `false` 表示升序。按非主键排序时再用主键区分同值记录 |
| `Page(limit, offset)` | 从偏移量 0 开始，每页 1–1000 条。省略时默认最多 100 条 |
| `List`、`Count`、`Paginate` | 列表、匹配总数、列表加总数。`Paginate` 发起两次查询，需要严格一致时传入具有相同快照的事务 |
| `Aggregate` | 支持 `COUNT`、`SUM`、`MIN`、`MAX` 和 `AVG`。结果可能为 SQL NULL 时使用可空目标类型 |
| `SelectSQL(q)` | 返回 SQL、参数切片和错误，可在执行前检查生成语句。记录日志时注意隐藏参数值 |

查询方法返回新值，分步增加条件用 `q = q.Where(...)`。表和列名取自映射，值使用驱动占位符。关联筛选可用 `Join`、`LeftJoin` 或 `WhereInQuery`，目标表通过另一仓储的 `Source()` 提供。连接查询只返回主表字段，一对多连接可能让主表行重复。需要按父键组织结果时用[批量加载](orm.md)。

## 双向游标分页

在上面的商品仓储中，列表持续有新记录写入时，可改用 `CursorPage`。首次请求传入空游标，下一页取当前页最后一行，上一页取第一行并将参数 `before` 设为 true。返回的布尔值表示当前翻页方向上是否还有数据。

~~~go
q := database.Query{}.Where("deleted_at", "=", nil).OrderBy("title", false)
rows, more, err := repo.CursorPage(ctx, db, q, nil, false, 20)
if err == nil && more {
    last := rows[len(rows)-1]
    next := &database.Cursor{Value: last.Title, Key: last.ID}
    rows, more, err = repo.CursorPage(ctx, db, q, next, false, 20)
}
~~~

页大小为 1 至 1000。排序值相同时按主键升序排列，反向查询返回的行仍按原顺序排列。仅按主键排序时只填 Key。排序列为 NULL 的行会排除。请保留相同的过滤条件、排序和权限范围，不与 Join 或 Page 叠加。翻页期间若排序值被修改，仍可能漏读或重复，需要一致快照时使用合适的事务隔离级别。

## 显式事务

下面的函数可保存为 `modules/app/insert.go`。传入同一个 `tx`，确保插入与随后的读取在同一事务里执行。仓储的 `Insert` 从独立参数取得主键，`Update` 会写入所有映射的非主键字段，包括零值。

~~~go
package app

import (
    "context"
    "database/sql"

    "example.com/inventory/models"
    "github.com/hyperf/hf/src/data"
)

func insertProduct(ctx context.Context, db *sql.DB, p models.Product) data.Outcome {
    repo, err := models.ProductRepository()
    if err != nil {
        return data.Outcome{State: data.NotStarted, Err: err}
    }
    return data.Within(ctx, db, func(tx *data.Scope) error {
        if err := repo.Insert(ctx, tx, p.ID, p); err != nil {
            return err
        }
        _, err := repo.Find(ctx, tx, p.ID)
        return err
    })
}
~~~

回调返回错误会触发回滚。`*data.Scope` 限当前回调内单个 goroutine 使用。局部失败需要保存点时调用 `tx.Nested(ctx, fn)`，SQL Server 使用 `tx.NestedSQLServer(ctx, fn)`。保存点回滚会撤销在其内部登记的提交回调。

| `Outcome.State` | 调用方处理 |
| --- | --- |
| `data.NotStarted` | 事务未开始，检查配置、连接和上下文 |
| `data.RolledBack` | 已确认回滚，按业务错误决定是否重试 |
| `data.Committed` | 写入已提交。若 `Err` 非空，检查提交后回调，只补偿失败的后续工作 |
| `data.Unknown` | 提交或回滚结果无法确认，先按业务唯一键核实状态，避免重复写入 |

把缓存失效等操作注册到 `tx.AfterCommit`。多个回调按登记顺序运行，共用 3 秒上下文预算，单项失败后仍执行后续项。对必须可靠投递的任务，在同一事务内持久化待处理记录，不能只依赖进程内回调。

## 连接池和读写分离

内置 `database` 组件创建共享 `*sql.DB` 和 `*database.Router`，在应用退出时关闭连接池。建池不会自动验证连通性，可在需要时调用 `db.PingContext(ctx)`。自建连接池可用 `database.ConfigurePool` 设置 `MaxOpen`、`MaxIdle`、`Lifetime`、`IdleTimeout`，最大空闲连接数不得超过最大打开数。

- `database.NewRepository` 默认 MySQL。其他驱动由应用注册，用 `database.NewRepositoryFor(database.PostgreSQL, models.ProductModel())` 等创建匹配的仓储。支持 MySQL、PostgreSQL、SQLite 和 SQL Server 的查询方言，列类型与取值范围仍要匹配目标数据库。
- `database.NewRouter(writer, replica)` 借用已有连接池。每个请求调用一次 `router.Session()`。普通查询传 `s.Reader()`，强制读取主库传 `s.Primary()`。通过 `s.Within` 写入后，已提交或结果未知的会话会继续读取主库。不要跨请求共享会话。
- 启用 MySQL GTID 且复制拓扑固定时，可在确认提交后用 `router.MySQLPosition(ctx)` 采样。用同一实例的 `router.SessionAfterMySQL(ctx, pos)` 创建后续会话，副本尚未追上时改读主库，探测失败会返回错误。位置只在当前进程和原路由器内有效。
- 按位置建立会话时检查主库可写状态、服务器 UUID、GTID 模式和已执行集合。之后在事务外每次执行 SQL 前重新检查主库，选用副本时再检查副本是否仍含所需 GTID。若原主降级、目标位置丢失或探测失败，调用返回错误，业务 SQL 不会发出。`QueryRowContext` 的错误通过 `Err` 或 `Scan` 取得。定位会话返回的执行器请按 `database.Executor` 使用，避免断言为 `*sql.DB`。
- 连接池须各自绑定单一实例，复制不可过滤。切换主库时先隔离旧主库并停止复用旧会话，确认新主库已包含所需提交，再重建路由并采样。在定位会话中使用 `s.Within` 时，框架在事务连接上复核主库，再进入业务回调。复核失败会尝试回滚，不执行回调。事务内沿用同一连接，不逐句探测。探测和随后的 SQL 之间仍可能发生切换，不能替代旧主隔离。

连接断开后，独立操作可以从连接池取得新会话。如果提交阶段返回 `data.Unknown`，先通过业务唯一键向主库核实，再决定是否补偿。服务器可能已经提交，客户端只丢失了成功回执。此时框架不会调用提交钩子或重放事务。保留原业务键，在确认包含该次提交的主库上核对金额、状态等业务字段。无法核实时返回待确认结果，避免换键再写。

### 配置读写池和建连回退

用当前版本的 `hf new --with database shop example.org/shop` 创建项目。使用框架模块的旧应用升级后，运行 `hf generate .` 和 `hf check .`。原来的单 DSN、`Open(*Options)` 和 `*sql.DB` 注入仍可使用。若应用自己注册了 `*database.Router`，请在重新生成前移除重复的提供方，或继续使用自己的装配。

在 `config/app.json` 的 `database` 对象里增加下列字段。保留 `database.dsn`，所有端点都复用它的用户名、密码、数据库名和驱动参数。生产环境通过[密钥文件](../core/config.md)提供 DSN。示例主机名需要替换成部署环境中的实际地址。

~~~json
{
  "database": {
    "write_addrs": "write-a:3306,write-b:3306",
    "read_addrs": "read-a:3306|read-a-backup:3306,read-b:3306",
    "dial_timeout": "2s",
    "read_timeout": "5s",
    "write_timeout": "5s",
    "max_open": 16,
    "max_idle": 4
  }
}
~~~

- 写池只有一个。未填 `write_addrs` 时沿用 DSN 地址。填写后，按逗号分隔的顺序为每条新连接尝试候选，替换 DSN 地址。部署方需保证每个写端点都可写且数据一致。组件不选主，不检查复制进度，也不重放已交给驱动执行的写入。
- `read_addrs` 每个逗号分隔项创建一个独立读池，项内用 `|` 分隔同一池的候选。上例有两个读池，第一个可回退到备用端点。未配置读池时，`Reader()` 使用写池。地址覆盖只支持 TCP，IPv6 需写作 `[::1]:3306`。GTID 定位要求各池固定连接单一实例，不能与同一池内的多地址回退混用。
- `max_open`、`max_idle`、`lifetime` 和 `idle_timeout` 逐池生效。上例单进程最多打开 48 条连接。初次建池不拨号，按需调用写池的 `PingContext` 或在读会话中查询。注入的 `*sql.DB` 就是路由器使用的写池。框架关闭时先逆序释放读池，再释放写池。
- 拨号、读、写三项各自优先使用组件显式值，其次是 DSN 的 `timeout`、`readTimeout`、`writeTimeout`，最后才是 2 秒、5 秒、5 秒。组件字段为空字符串时继承 DSN，显式 `0s` 关闭对应驱动超时，负值无效。调用方的取消和截止时间始终有效。
- 多候选池在每次建连时取调用方和拨号超时中较早的截止时间，把剩余时间均分给尚未尝试的端点。预算覆盖拨号和握手，快速失败节省的时间留给后续端点。若拨号超时为零且调用方没有截止时间，慢端点可能阻塞后续尝试。单一端点沿用驱动的拨号、读取和写入超时。网络故障、连接数已满（1040）和实例正在关闭（1053）可切换候选。认证失败直接返回，错误保留 MySQL 错误码并隐藏服务端消息。

握手超时等驱动诊断可能把本地和目标地址直接写入标准错误。组件在创建写池和读池时设置 `mysql.NopLogger`，关闭握手及后续操作的驱动日志。应用通过 `mysql.SetLogger` 设置的全局日志器对这些池无效。其他连接池和调用方收到的错误不受影响。

直接在 Go 中创建时，用 `components/database.OpenWriter` 和 `OpenRouter` 传入同一份 `*ConnectionOptions`。成功打开写池后立即登记关闭回调。创建路由器失败时，已创建的读池会自动释放，写池仍由调用方负责。成功时再登记路由器的关闭回调。

### 在同一读池内轮换首选端点

如果两个副本可互换，但每个进程最多只能打开一条读连接，可将上例中的读池和连接上限改为以下配置。用 `|` 把两个地址放进同一个 `*sql.DB`，共享打开和空闲连接上限。写池另有一份相同的额度。

~~~json
{
  "database": {
    "read_addrs": "round_robin(read-a:3306|read-b:3306)",
    "max_open": 1,
    "max_idle": 1
  }
}
~~~

在 `read_addrs`（Go 中的 `ConnectionOptions.ReadAddrs`）中，用 `round_robin(...)` 包住一个读池的候选地址，该池就会在**新建物理连接**时轮换首选地址。上例连续四次建连依次首选 A、B、A、B。遇到可回退的错误时，从本次首选地址起循环尝试，每个候选最多一次。若两个副本都返回 1040，尝试顺序为 `AB BA AB BA`。

各池独立选择策略。例如 `round_robin(a:3306|b:3306),c:3306|d:3306` 中，第一池轮换首选端点，第二池始终先尝试 C。写池保持原顺序。复用空闲连接不会触发轮换，连续查询可能都落到同一个副本。建连预算、取消和认证错误的处理规则保持不变，组件不会重放已发出的 SQL。使用 GTID 定位时，每池仍须绑定单一实例。

### 只对可重复的查询回主

[按 ID 查商品的可运行示例](../../src/components/database/example_test.go)使用注入的 `*database.Router`。每个请求创建一次 `s := router.Session()`，调用 `catalogName(ctx, s, 42, false)`。如果业务需要在另一个请求写入后确认未命中，把最后一个参数改为 `true`。在框架仓库根目录执行下面的命令可运行内存驱动示例和故障用例，无需启动 MySQL。

~~~sh
GOWORK=off go test -count=1 -v -run '^(Example|TestCatalogName.*)$' ./src/components/database
~~~

示例把副本查询限制在剩余时间的一半以内，上限 100 毫秒。遇到连接故障或副本子超时，再用原请求的剩余时间查一次主库。普通未命中默认返回 `sql.ErrNoRows`，只有明确选择确认才回主。权限错误、SQL 错误和调用方取消会直接返回。只有写池、已提交后固定读主库、事务内或使用 GTID 定位时，示例沿用原会话决定的连接，只查一次。

### 为同步任务设置连接预算

先按数据库实例计算可用连接数。给运维和后台作业留出余量，再把剩余连接分给所有服务副本的读写池。滚动升级期间要把新旧副本同时算入。默认的 `database/sql` 池不限制打开数，通常只保留两个空闲连接。突发并发结束后，多余连接会关闭。

假设每个进程有 12 个并发任务，预算允许该进程的写池占用 8 条连接。可以在启动时为新建的 `*sql.DB` 调用 `database.ConfigurePool(db, database.PoolOptions{MaxOpen: 8, MaxIdle: 8})`，检查返回的错误，再把池交给处理器共享。成功后 `db.Stats().MaxOpenConnections` 应为 8。空闲上限不会预先建立连接。示例未限制连接寿命与空闲时间，有这两项要求时应在同一次调用中传入 `Lifetime` 和 `IdleTimeout`。

- 用相同流量比较 `db.Stats()` 中 `MaxIdleClosed`、`WaitCount`、`WaitDuration` 的增量。前者增长快说明连接频繁超过空闲上限，后两者反映等连接的次数和累计时间。并发等待会重叠，另测每笔任务的总耗时与事务提交耗时。
- 若仍有排队且数据库有余量，再试更高上限。提交已经变慢时，先检查数据库负载与持久化延迟。结合[按键分区](../services/queue.md#按键分区处理同步任务)区分等连接和等分区。
- 在事务内沿用同一个 `*sql.Tx`，不要持有连接再向池申请另一条连接。所有任务都这样做时，有限的池可能耗尽并互相等待。给数据库操作传入有超时的上下文。
