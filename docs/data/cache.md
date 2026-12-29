# 缓存与租约

[开发者手册](../README.md) · [数据库与事务](database.md) · [ORM 模型](orm.md) · [数据库迁移](migrations.md)

`cache.Store` 通过 Redis 存取字节串。适合缓存查询结果、合并同一键的并发回源，以及为短时任务申请独立租约。请先决定缓存键对应哪一份数据、允许陈旧多久、写入数据库后由谁删除缓存。

## 配置 Redis

[商品应用](database.md)用 `hf new --preset minimal --with cache` 创建。模板在 `modules/app/redis.go` 提供 `*redis.Client` 和 `*cache.Store`，可以把需要的类型直接写进命令或路由函数的参数。配置项为 `redis.addr`、`redis.password`、`redis.prefix`。环境配置可以覆盖默认值。

主线和新建的 Redis 应用采用 go-redis v9.17.3，包含[拨号队列清理修复](https://github.com/redis/go-redis/pull/3680)。持续拒绝连接时，旧版 v9.17.2 可能在客户端中保留已完成的拨号请求。已有应用需检查实际选用的版本。在应用目录运行 `GOWORK=off go list -m github.com/redis/go-redis/v9`，随附框架的项目还要在 `framework/` 中核对。仍用 v9.17.2 时，更新直接依赖该模块的 go.mod 和 go.sum 后重新构建，已用带该修复的后续版本无需降级。仅更换 hf 不会改写已生成的应用。

### 控制重试与连接池

使用当前组件的单机应用可以在 `config/app.json` 的 `redis` 对象中加入下列字段，或用 `HF_CFG__REDIS__MAX_RETRIES=-1` 单独关闭命令重试。ACL 密码仍通过 `redis.password` 的密钥文件提供。更新框架后运行 `hf generate .` 和 `hf check .`，让已有应用装配新增选项。原来的 `Open(*Options)`、`*Options` 和 `*redis.Client` 仍可使用。

~~~json
{
  "redis": {
    "username": "worker",
    "max_retries": -1,
    "dial_timeout": "2s",
    "read_timeout": "3s",
    "write_timeout": "3s",
    "pool_size": 16
  }
}
~~~

- `max_retries` 缺省或为 0 时沿用驱动策略。单机默认最多重试 3 次。正数设置每个节点客户端的额外尝试次数，Cluster 路由层还有独立的重定向和重试预算。
- `-1` 关闭命令自动重试。Redis 可能已经执行了 `INCR`，即便客户端收到 EOF 也应先按业务凭据核对结果。不要直接重发。建连阶段的拨号尝试与命令重放分开处理。
- `dial_timeout` 必须大于零。读写超时和池大小为 0 时使用驱动默认值。调用方的更早截止时间仍然有效。池大小按节点计算。客户端延迟建连，可用 `Ping(ctx)` 主动检查。
- `prefix` 由缓存和队列等使用方构造键。直接调用客户端时自行拼好完整键，组件不会再加一遍。

### 使用 Redis Cluster

应用自行管理客户端时，使用 `github.com/hyperf/hf/src/components/redis` 的 `OpenUniversal`。下面的函数接收种子地址和部署方提供的 ACL 凭据，返回客户端及关闭回调。把回调交给应用生命周期管理，退出时调用一次。

~~~go
package app

import (
    "time"

    component "github.com/hyperf/hf/src/components/redis"
    "github.com/redis/go-redis/v9"
)

func OpenCounters(seeds, username, password string) (redis.UniversalClient, func() error, error) {
    return component.OpenUniversal(&component.ClientOptions{
        Mode: "cluster", Addrs: seeds, Username: username, Password: password,
        Prefix: "counters", DialTimeout: 2 * time.Second, MaxRetries: -1,
    })
}
~~~

`Addrs` 使用逗号分隔的 `host:port`，如 `redis-a:6379,redis-b:6379`。只填一个种子仍使用集群协议，`DB` 必须为 0。使用返回的 `redis.UniversalClient` 接口调用。关闭重试后，明确的 `MOVED` 和 `ASK` 仍会转发。客户端不会因丢失响应而重放单条命令或整个流水线，也不会因 `Watch` 回调返回 EOF 再次执行该回调。流水线发生错误时逐条核对结果。

`OpenUniversal` 的单机模式使用 `Mode: "standalone"` 和 `Addr`。生成应用的默认 `OpenClient` 提供单机 `*redis.Client`，直接给它配置集群模式会在启动时失败。队列、缓存和就绪检查模板仍依赖单机客户端，可靠队列的多键 Lua 脚本也要求键在同一槽。需要独立集群计数器时，保留单机队列连接，单独管理上面的客户端。

## 缓存操作

已有同步 `go-redis/v9` 客户端也可直接调用 `store, err := cache.New(client, "inventory_local")`。客户端由创建者关闭。命名空间只能包含 1–64 个英文字母、数字、下划线或连字符。按应用和环境区分命名空间，按租户、权限范围和数据版本区分业务键，避免不同用户共用不应共享的数据。

| 方法 | 行为 |
| --- | --- |
| `store.Get(ctx, key)` | 返回 `value, hit, err`。先检查 `err`，再检查 `hit`。空字节串也能命中 |
| `store.Set(ctx, key, value, ttl)` | 覆盖现有值，撤销旧加载器的回填资格 |
| `store.Delete(ctx, key)` | 删除值并阻止仍在执行的旧加载器重新写回 |
| `store.Remember(ctx, key, ttl, load)` | 命中时返回已有值，未命中时竞争加载资格，成功后写回并返回 |
| `store.RememberAhead(ctx, key, ttl, ahead, load)` | 在过期前的指定时间内由一个请求同步刷新，其他请求仍可读未过期的值 |

键不能为空。写入和回填的 TTL 至少为 1 毫秒，按整毫秒向下取整。框架保留字节内容，使用 JSON 时由调用方控制编码格式。

## 缓存商品标题

接续[模型示例](orm.md)，确认商品 42 已写入。在 `modules/app/title.go` 中添加读取命令。这里只缓存单一语言、同一可见范围内的公开标题。

~~~go
package app

import (
    "context"
    "database/sql"
    "fmt"
    "time"

    "github.com/hyperf/hf/src/cache"
)

func titleKey(id uint64) string {
    return fmt.Sprintf("product-title:v1:%d", id)
}

//hyperf:command products title
func ProductTitle(ctx context.Context, _ []string, db *sql.DB, store *cache.Store) (string, error) {
    products, err := productModel()
    if err != nil {
        return "", err
    }
    ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
    defer cancel()
    const id = 42
    raw, err := store.Remember(ctx, titleKey(id), time.Minute,
        func(ctx context.Context) ([]byte, error) {
            row, err := products.Find(ctx, db, id)
            if err != nil {
                return nil, err
            }
            return []byte(row.Title), nil
        })
    if err != nil {
        return "", err
    }
    return string(raw), nil
}
~~~

`Remember` 的加载资格持续 30 秒，与本例缓存的 1 分钟有效期相互独立。其他请求约每 20 毫秒重新检查一次，所以应给上下文设置期限。回源函数应能重复执行，避免递归等待同一键。回源返回错误时不会缓存该错误。加载过慢、并发删除或覆盖会让旧请求失去写回资格，此时可能返回 `cache.ErrLost`。

## 提前刷新热门键

若商品标题缓存一分钟，希望在最后十秒内刷新，可将上例的调用改为 `store.RememberAhead(ctx, titleKey(id), time.Minute, 10*time.Second, load)`，其中 `load` 为上例的查询函数。刷新窗口按整毫秒计算，至少一毫秒且小于缓存有效期。只有请求到来才会刷新，首个取得租约的请求同步等待查询，其他命中请求直接返回。键不存在时其他请求等待回填或上下文取消。

- 加载器失败时会再读一次 Redis。如果还有有效值，调用方会同时收到这个值和加载错误。对允许降级的读取，可记录错误并使用非 nil 的值。刷新失败不会延长旧值的有效期。
- 若旧值已过期、被删除，或 Redis 读取失败，则没有可用的回退值。加载器成功但已丢失租约时返回 `cache.ErrLost`，应按业务需求重新查询。普通写入和删除会撤销正在进行的刷新。
- 刷新与 `Remember` 共享 30 秒租约。保持加载函数可重复执行，设置短于租约的查询期限。Redis 异步复制丢失最近写入时，租约不能保证外部操作互斥。

## 在事务提交后删除旧值

创建 `modules/app/change_title.go`。在写入事务内登记删除回调，事务回滚时保留原缓存。此例专门操作前面创建的商品 42。

~~~go
package app

import (
    "context"
    "database/sql"
    "errors"
    "fmt"

    "github.com/hyperf/hf/src/cache"
    "github.com/hyperf/hf/src/data"
)

//hyperf:command products rename
func ChangeTitle(ctx context.Context, args []string, db *sql.DB, store *cache.Store) (string, error) {
    if len(args) != 1 || args[0] == "" {
        return "", errors.New("usage: products rename TITLE")
    }
    products, err := productModel()
    if err != nil {
        return "", err
    }
    const id = 42
    out := data.Within(ctx, db, func(tx *data.Scope) error {
        before, err := products.Find(ctx, tx, id)
        if err != nil {
            return err
        }
        next := before
        next.Title = args[0]
        if err := products.UpdateDirty(ctx, tx, before, next); err != nil {
            return err
        }
        tx.AfterCommit(func(ctx context.Context) error {
            return store.Delete(ctx, titleKey(id))
        })
        return nil
    })
    if out.Err != nil {
        return "", fmt.Errorf("rename (%s): %w", out.State, out.Err)
    }
    return "updated", nil
}
~~~

在项目根目录运行。第一次应返回 `茶杯`，修改后再次读取应返回 `青瓷杯`。

~~~bash
hf generate .
go run . products title
go run . products rename 青瓷杯
go run . products title
~~~

数据库提交与 Redis 删除之间存在时间窗口。如果命令报错且状态为 `committed`，数据库已更新，需补偿缓存删除。状态为 `unknown` 时先向主库核实结果。线上应用需让修改、软删除和恢复等所有写入路径执行相同的失效处理，例如集中到 `orm.Options.AfterCommit`。提交回调在进程退出时可能丢失，强一致读取应直接访问主库。

## 需要缓存完整模型时

使用完整框架模块的项目还可导入 `github.com/hyperf/hf/src/modelcache`。默认离线模板没有内嵌该包。`modelcache.New` 接收存储、有效期、主键提取函数和缓存键构造函数。模型须能无损地进行 JSON 编解码。

搭配[数据库会话](database.md)使用时，`Model.Find` 在普通未命中时从主库回填并核对主键。事务中、提交后需读取主库的会话以及带 GTID 位置的会话会绕过共享缓存。`Model.AfterCommit` 可接到 ORM 的同名回调，`Forget` 可用于补偿单条失效。

## 持久化失效补偿

在引用完整框架模块的工程中，用 `modelcache.NewInvalidationsFor(database.PostgreSQL, db, "pending_cache", forget)` 创建 PostgreSQL 失效队列。原来的 `NewInvalidations` 仍使用 MySQL。每个缓存命名空间使用独立表，回调必须能安全重复执行。

1. 把 `q.Migration(1)` 加入迁移计划，按项目实际顺序指定版本。为避免丢失待处理记录，迁移没有自动删除表的 Down 语句。
2. 在业务写入的同一 `data.Scope` 内调用 `q.Enqueue(ctx, tx, key)`，将错误返回给事务。提交后立即尝试删除缓存，进程退出或删除失败时，记录保留在数据库。
3. 后台定期运行 `q.Replay(ctx, 100)`，检查错误并记录成功确认数。多进程可能重复调用 forget，确认按事件 ID 删除。一次失败不会删除同一业务键的其他事件。

### 补偿期间读取模型

如果删除失败，其他进程依然可能命中旧缓存。用 `guarded, err := memo.WithInvalidations(q)` 获取受保护的模型副本，检查错误后让所有需要此保证的读路径调用 `guarded.Find`。原模型的读取策略保持不变。

- 创建 `q` 和 `database.Router` 时传入同一个主库连接池。每次写入都在同一事务内登记与模型完全一致的键，删除回调使用该命名空间的 `store.Delete`，同时撤销尚未完成的回填资格。
- 普通会话在访问 Redis 前向主库查询该键是否有待确认记录。有记录时直接用主库加载，不写回缓存。主库连接池不匹配或查询失败时返回错误。事务、写后粘主和 GTID 定位会话继续绕过共享缓存。
- 最后一条删除确认后，后续读取可重新回填。晚到的旧回填若失去资格会返回 `cache.ErrLost`。只补偿缓存删除，切勿重做已经提交的业务修改。
- 每次普通读取多一次 SQL。监控积压，大表可为 `cache_key` 增加索引。检查与并发提交之间没有全局锁，漏登记写入、切主后已确认的删除丢失也无法靠待处理表识别。需要直接核对数据库时请使用已确认的主库。

## 独立任务租约

`lock, err := store.Acquire(ctx, "report:daily", 10*time.Second)` 为业务任务申请租约。已有持有者时返回 `cache.ErrBusy`。持有者可以调用 `lock.Renew(ctx, ttl)` 和 `lock.Release(ctx)`，两者都会校验当前令牌。失去资格会返回 `cache.ErrLost`，此时应停止需要独占执行的工作。

租约到期后新持有者可以进入，旧进程可能仍在运行。外部写入仍需使用数据库约束、版本校验或业务幂等键。缓存值、加载资格和业务租约分别存储，同名缓存的删除不会释放业务租约。
