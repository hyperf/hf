# 仓储、分页与连接池

设计商品分页和数据库访问层？提交状态不明选 [hf-data-recovery](hf-data-recovery.md)。

Implement HF repository queries, cursor pagination and connection budgets.

## 实施步骤

1. 应用注册实际驱动。`database.NewRepository` 默认 MySQL，PostgreSQL、SQLite、SQL Server 用 `database.NewRepositoryFor` 配方言，核实列范围。按所有副本、读写池与部署重叠期分配连接，`database.ConfigurePool` 后观察 `db.Stats()`。
2. MySQL 组件的 `database.read_addrs` 用逗号分读池，池内用 `|` 分隔共享连接额度的候选。副本可互换时，用 `round_robin(a:3306|b:3306)` 按新建物理连接轮换首选端点。复用连接不轮换，未启用轮换的读池和写池仍按序回退。GTID 定位要求每池固定一个实例。
3. `q = q.Where("tenant_id", "=", tenant)` 用映射列与参数。`transaction.Within` 内只用传入的 tx，勿再向池借连接。检查 `Scan` 与 `Rows.Err()` 并返回意外错误，驱动可能到读取结果时才报告失败。`Paginate` 的总数和列表分两次查询，严格一致需同一快照。

4. 局部更新先核对项目是否提供 `UpdateColumnsWhere`。在 `repo.UpdateColumnsWhere(ctx, tx, id, where, changes)` 里用非空的单表 `Where` 或 `WhereIn` 检查租户、未删除状态和预期版本，不能加连接、排序、分页或子查询。租户取自认证身份。按字段权限收集修改，空集跳过，版本由服务端检查范围后递增。仓储不触发模型事件，命中一行后才登记 `tx.AfterCommit`。进程退出后仍须补发的消息改用[事务 Outbox](hf-queue.md)，在同一个 MySQL 事务内调用 `outbox.Enqueue(ctx, tx, msg)`，将错误返回给事务。

5. 单表遍历先确认运行时提供 `Repository.ChunkByID`，调用 `repo.ChunkByID(ctx, db, q, size, visit)`。主键稳定且 `Dest` 首项指向可绑定的主键。批量大小 1 至 1000，查询仅用 `Where`、`WhereIn` 过滤。方法按主键升序读取，回调前保存末行主键。回调返回 `true, nil` 继续，`false, nil` 提前结束，错误向上传递。需要同一快照时显式传入合适隔离级别的事务。

6. 要统计一页父记录各有多少条关联，选 [ORM 关联统计](hf-orm.md)。核对 SQL 可用 `repo.Source().GroupKeysSQL(q, "category_id", true)`，最后一个参数决定是否返回计数。手动编译时须自行传入键集、租户和软删除条件。ORM 每批最多 500 个不同键，连同过滤条件每条语句最多绑定 999 个参数。

组件创建的 MySQL 读写池使用 `mysql.NopLogger`，握手及后续驱动诊断不写入 stderr。其他池的日志和调用方收到的错误不受影响。记录错误前仍需脱敏。

需要单独撤销一批写入时，用 `tx.Nested(ctx, fn)`，SQL Server 用 `tx.NestedSQLServer(ctx, fn)`。让内层返回错误，局部回滚和保存点清理均成功后，外层才可处理预期冲突。保存点失效或检测到整笔回滚时，立即把错误返回给外层，按[事务结果对账](hf-data-recovery.md)。不要换用连接池补写。

只需通用事务时使用 `github.com/hyperf/hf/data/transaction`。该包不注册驱动，按需显式导入，核对 `sql.Drivers()` 和 `go list -deps .`。完整模块的旧 `data` 入口仍会引入 MySQL 和 Redis。原类型别名可继续使用，反射的声明包路径已变化。

MySQL 连接只需临时设置 `@tenant` 时，先核对 `go doc github.com/hyperf/hf/poolguard/mysqlsession.WithTenant`，由应用显式选择驱动并传入连接池。回调内关闭结果集，不保留会话。设置变量不能替代权限检查。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/database.Cursor`，先对照排序值、主键与数据库列类型。

在隔离库准备 ID 为 2、5、9 的三行，每批两行，回调内删除本批。核对第二批仍能读到 9，且三个编号只处理一次。另测首批停止、取消或报错后没有后续查询。

用两个独立连接提交同一版本的修改，预期只有一次写入和一次提交后通知。让另一连接先转移租户或软删除记录，再提交旧请求，预期零行且无通知。回滚不得触发通知。MySQL 默认同值更新也可能返回零行，`clientFoundRows=true` 报告匹配行数，不能只看零行就判定记录不存在。

## 场景一 · 同名商品翻页

- 前置 隔离库含标题 A、A、B 及唯一主键，排序列非空。
- 操作 按 title 排序，`repo.CursorPage(ctx, db, q, nil, false, 2)` 后以末行标题与主键构造 `database.Cursor` 取下一页，从首行反向翻回。
- 预期 同名项按键稳定排序，空页不越界。不混用 Join 和 Page，另列各驱动实测结果。
- 失败与清理 核对过滤条件和排序是否变动，删除测试数据。

## 场景二 · 连接预算耗尽

- 前置 专属测试池最大连接一条，持有该连接。
- 操作 用短期限 `context.WithTimeout` 从池执行查询，再释放占用重试读取。
- 预期 首次等待可取消，`WaitCount` 增长，释放后读取可用。
- 失败与清理 若超时不生效，检查驱动、上下文和连接归还，关闭专属池。

### MySQL 组件补充检查

- 用两个健康的隔离副本设置 `ReadAddrs="round_robin(a:3306|b:3306)"`、`MaxOpen=1`、`MaxIdle=0`。在新读池串行执行三次 `SELECT @@server_uuid` 并分别读取结果，预期依次命中 A、B、A。改用 `ReadAddrs="a:3306|b:3306"` 重建池，预期均命中 A。先关闭读池再关闭写池。
- 在独立进程中让回环端点接受连接后保持静默，设置短读取超时和更长的调用期限。分别检查组件读写池的 `PingContext` 返回错误匹配 `ErrConnect`，stderr 无端点信息，最后关闭连接池和监听器。

## PHP 对照边界

- 部分迁移 · `hyperf/database`、`hyperf/db`、`hyperf/db-connection`、`hyperf/database-sqlite`、`hyperf/database-pgsql`、`hyperf/database-sqlserver`、`hyperf/paginator`
- Go 原生替代 · `hyperf/pool`

主线手册 · [数据库连接、查询与事务](https://github.com/hyperf/hf-docs/blob/main/data/database.md)
