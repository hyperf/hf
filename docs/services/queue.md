# 异步队列

[开发手册](../README.md) · [Kafka、NATS 与 NSQ](brokers.md) · [定时任务](scheduler.md) · [部署与停机](deployment.md)

把发邮件、生成报表等耗时操作放进独立消费进程。发布端只等队列接受消息，消费者按任务名调用处理函数。业务需要跨进程重启保留重试次数、查看失败原因和人工重放时，选用 `jobs dispatch` 和 `jobs run`。

## 创建并处理第一个任务

准备一套独立的 Redis 6.2 或更高版本实例。以下命令假定本机开发实例在 `127.0.0.1:6379`，无需密码。生产者和消费者使用相同的应用版本和 Redis 前缀。不同应用或环境请设置不同前缀。

在第一个终端创建项目并启动消费者。

~~~bash
hf new --with queue demo example.org/demo
cd demo
hf make service greeting
hf build .
./dist/app jobs dispatch --help
./dist/app jobs replay --help
export HF_CFG__REDIS__ADDR=127.0.0.1:6379
export HF_CFG__REDIS__PREFIX=greeting_dev
./dist/app jobs run
~~~

在第二个终端进入相同的 `demo` 目录，配置相同的环境变量并投递任务。

~~~bash
export HF_CFG__REDIS__ADDR=127.0.0.1:6379
export HF_CFG__REDIS__PREFIX=greeting_dev
./dist/app job greeting order-1 你好 | ./dist/app jobs dispatch
./dist/app jobs status order-1
~~~

`job greeting` 把任务编码成一条 JSON 消息，`jobs dispatch` 从标准输入读取它。收到 `{"status":"accepted"}` 后可以查询任务状态。等 `state` 变为 `done`，在**消费进程的工作目录**读取结果。

~~~bash
cat var/jobs/results/greeting/job-order-1.txt
~~~

默认内容为 `job:greeting:你好`。示例使用本地文件演示结果，可通过 `HF_JOB_DIR` 改变存储根目录。多副本部署时，请改用可共享的业务存储。真实敏感数据请由应用构造，或从受保护的文件重定向到 `jobs dispatch`，避免明文出现在命令行参数中。

## 编写处理函数

只需要任务时可以执行 `hf make job welcome`。已有 `greeting` 服务时，打开 `modules/service_greeting/entry.go`，查看 `//hyperf:job greeting` 标记的 `Job` 函数。装配器会按声明的类型解码负载，并注入服务依赖。下面是一个独立的示例，可保存为 `modules/service_greeting/report.go`。

~~~go
package service_greeting

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hyperf/hf/src/queue"
)

type Report struct {
	Month string `json:"month"`
}

//hyperf:job report
func ProcessReport(ctx context.Context, id string, in Report) error {
	if in.Month == "" {
		return queue.Permanent(errors.New("missing month"))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	slog.InfoContext(ctx, "report requested", "id", id, "month", in.Month)
	return nil
}
~~~

保存后执行 `hf generate .`，停止旧的 `jobs run`，改用 `go run . jobs run` 加载新声明。另一个终端在同一目录用相同的 Redis 配置运行下列命令。

~~~bash
printf '%s\n' '{"id":"report-01","name":"report","payload":{"month":"2025-01"}}' |
  go run . jobs dispatch
go run . jobs status report-01
~~~

返回 `nil` 表示本次执行成功。只有业务结果已经提交后才应该返回成功。依赖暂时不可用时返回普通错误，参数永久无效时返回 `queue.Permanent(err)`。把 `ctx` 传给数据库或外部客户端，让超时和停机可以中止等待。

## 选择对应的消费者

| 投递方式 | 启动进程 | 数据和失败处理 |
| --- | --- | --- |
| `jobs dispatch` 读取标准输入 | `jobs run` | 注册任务，Redis 持久化重试状态和死信，支持查询与人工重放 |
| `jobs publish MESSAGE` | `jobs work` | 注册任务的普通 Redis Stream。终止失败保留为待确认消息，修复后再接管 |
| `POST /jobs/{id}` 或 `schedule` | `worker` | 示例字符串任务，结果通过 `GET /jobs/{id}` 读取 |

三个入口使用独立的 Stream。`jobs status`、`jobs stats` 和 `jobs dead` 只查询第一行的任务。若已经启动消费者，状态却一直不变，先核对进程命令、Redis 实例、前缀及任务声明。每个进程单独启动，运行 HTTP 服务不会自动启动消费者。

开发时可用 [`hf dev --with`](../quick-start/cli.md#开发时自动重启) 同时启动 HTTP 和所选消费者，使用 `hf list --app` 核对应用支持的命令。部署后用 `./dist/app --help` 核对当前项目包含哪些消费者。查询单个命令的帮助不会投递、确认或重放消息。实际查询 `jobs stats`、`jobs dead` 和 `jobs status ID` 时，请使用与 `jobs run` 相同的 Redis 配置和前缀。

## 重试和死信重放

`jobs run` 默认每 100 毫秒检查最多 32 条到期记录。每代任务最多尝试 3 次，前两次普通错误分别退避 1 秒、2 秒。单次处理有 3 秒协作超时，执行租约为 5 秒。永久错误和未知任务直接进入死信。重启消费者会保留已消耗的尝试次数。需要调整时，在生成项目的 `modules/app/queue.go` 中修改 `DurableJobs` 和 `RunJobs`。

~~~bash
./dist/app jobs stats
./dist/app jobs dead
./dist/app jobs status order-1
~~~

- `outstanding` 包括等待、传输中和执行中的任务。`due` 属于其中已到期或租约已过期的部分。`dead` 是待人工处置的死信总数。
- `jobs dead` 返回最早的 100 个死信 ID。`jobs status` 返回状态、尝试次数、失败原因和代次 `generation`。先查日志、修复依赖或处理器，再核对是否已经产生外部副作用。
- 确认任务处于死信且当前代次为 0 时，执行 `./dist/app jobs replay order-1 0`。命令会核对状态和代次，成功后代次递增、尝试次数归零。若发生冲突或未收到回复，重新查询后再决定如何处理。

### 根据下游响应延后重试

在可靠队列的处理函数中，若下游要求至少等待 30 秒，返回 `reliable.RetryAfter(err, 30*time.Second)`。对普通临时错误，队列取请求等待时间和当前重试计划中的较大值，向上取整到毫秒，并把下次执行时间写入 Redis。无需占用消费者等待。延迟只影响这一次重试。超时沿用原超时策略，永久错误和尝试耗尽仍进入死信。为不可信的下游等待值设置业务上限。

修复故障后，可通过 Go 接口错开死信恢复时间。读取死信记录后调用 `q.ReplayAfter(ctx, id, record.Message.Generation, 5*time.Minute)`，检查返回错误。延迟须为非负整毫秒。成功后旧票据失效，尝试次数归零，新一代任务按 Redis 时间延迟五分钟。若返回 `reliable.ErrConflict`，应重新查询记录。现有 `ReplayAt` 和命令行重放仍立即调度。

## 幂等与停机

`jobs dispatch` 接受单条不超过 64 KiB 的消息，可附一个换行。首次提交省略 `generation`。同一前缀中的 ID 跨任务名共享。使用相同 ID 和相同编码内容重复提交可复用已有记录，更改内容可能触发冲突。默认成功记录保留 24 小时，死信保留到重放。请为 Redis 配置合适的持久化和容量策略，避免驱逐未完成任务。

队列按至少一次投递设计。进程可能在外部写入成功后、登记完成前退出。消费者应使用稳定的业务唯一键、事务内幂等记录或下游幂等接口。发送终止信号后等待消费者退出，留足在途任务清理时间。若进程被强制终止，其他消费者可以在租约过期后重新调度。

例如订单扣款，使用订单号和操作类型作为唯一键，把幂等记录与账本变更放在同一笔数据库事务中。若数据库已提交、HTTP 回复中断，重试仍使用同一个键。命中已有记录时核对金额和业务内容，一致时返回成功，冲突时停止并核查。幂等记录应覆盖全部重试和人工重放周期。Redis 中的任务保留时间不能替代业务唯一约束。

### 为外部消息建立 MySQL 事务回执

使用主模块的 `src/queue/outbox` 包，先通过迁移在业务库执行 `outbox.InboxSchema` 建立 InnoDB 表 `hf_inbox`。不要求生产者写入 `hf_jobs`。给每个逻辑订阅者一个稳定名称，所有副本共用。调用 `(outbox.Store{DB: db}).Inbox("billing", apply)`，检查错误后把得到的处理函数交给消费者。

`apply` 的签名是 `func(context.Context, *sql.Tx, queue.Message) error`。只在传入的事务里执行本地 SQL，不自行提交、回滚或执行会隐式提交的 DDL。函数返回错误会回滚业务写入和回执。返回成功时两者一起提交，随后驱动才能确认消息。

- 相同订阅名和消息 ID 的并发投递会在数据库中串行核对。成功后再收到相同内容，直接返回成功。重放代次变化也复用原回执。
- 按 `queue.Encode` 的结果核对内容，计算前将代次归零。任务名、负载或 JSON 对象键顺序变化可能返回 `outbox.ErrMismatch`。隔离冲突消息并排查生产者，避免无限重投。
- 不同订阅者各执行一次。回执没有自动过期机制，清理前应确认所有重投和人工重放窗口都已关闭。HTTP 调用和其他库的写入仍需各自的幂等保证。

### RabbitMQ 仲裁队列换主

先在 RabbitMQ 上将目标虚拟主机的默认队列类型设置为 `quorum`，用新队列启动 `rabbit.New`，确认已建立三个副本且多数成员可用。驱动使用服务端默认队列类型，不会自动转换现有经典队列。

连接所在节点宕机时，等待旧消费调用退出，关闭旧驱动，再连接存活节点。确认只能在收到该消息的原通道上发送，不要把旧通道的投递编号交给新连接。按发布方的 `Message.ID` 和实际业务结果逐笔对账。

若 MySQL 已入账而确认丢失，同一 ID 可能再次投递。让所有副本共用 `outbox.Store.Inbox` 的订阅者名和回执表，并把业务写入放在同一事务里。核对回执和业务记录后再确认重投。跨库写入和外部调用需要各自的幂等保障。

### 使用 RabbitMQ 原生死信队列

直接消费业务消息时，可用主模块中的 `rabbit.NewWithDeadLetter(cfg, "orders.dead")` 创建驱动。应用需要声明队列、发布与消费权限。驱动声明独立的持久化死信队列，源队列通过默认交换机指向它。同一源队列的生产者和消费者须使用一致的声明参数。给已有队列增设参数前请先迁移，否则 RabbitMQ 会拒绝不匹配的声明。

| 消费结果 | 驱动行为 |
| --- | --- |
| 成功 | 确认当前消息 |
| 消息无法解码或处理器返回 `queue.Permanent(err)` | 拒绝且不重新入队，由 RabbitMQ 路由至死信队列，继续下一条 |
| 普通错误或处理失败时上下文已取消 | 重新入队并退出本轮消费，调用方按退避策略重启 |
| 提交后确认前断线 | 用新连接恢复消费，按事务回执去重 |

原有 `rabbit.New` 仍对失败消息重新入队并退出。使用原生死信时不要同时用会吞掉终态错误的自定义死信处理器。监控死信目标的可用性和积压，原生转发在目标不可用时可能丢失消息。检查原始消息与死亡原因后，再决定是否重发。Redis 的 `jobs replay` 不操作 RabbitMQ 死信队列。

## 按键分区处理同步任务

自建服务若在一次调用中发布任务、调度、消费、提交事务并等待确认，单个慢提交可能挡住所有请求。可以用 `queue.NewPartitions` 将互不依赖的任务分开。普通的 `jobs dispatch` 和 `jobs run` 用法不变。

下面的示例需要当前主模块的 `src/queue`、标准库 `context` 和 `fmt`。用 8 个分区时，`invoice-1` 对应下标 `2`。可在仓库根目录运行 `GOWORK=off go test -run '^ExamplePartitions_Do$' ./src/queue` 核对输出。

~~~go
partitions, err := queue.NewPartitions(8)
if err != nil {
    panic(err)
}
ctx := context.Background()
err = partitions.Do(ctx, "invoice-1", func(index int) error {
    fmt.Println(index)
    return nil
})
if err != nil {
    panic(err)
}
~~~

- 服务启动时创建一份分区表，所有请求共享。分区数为 1 至 65536，按键的 UTF-8 字节计算 FNV-1a 32 位散列，取分区数的余数。键遵循消息 ID 的约束。相同键和散列到同一分区的不同键互斥，不保证到达顺序。
- 为每个下标预先创建独立的可靠队列前缀、流和驱动。在回调中通过下标取得这组对象，完成整次处理及确认后再返回。单次调度可能先取得已有的到期任务，不能仅凭分区推断票据归属，必须核对消息 ID。不要让多个分区同时消费同一驱动。
- 等待时可以取消。进入后由回调将请求上下文传给所有阻塞操作。回调最多执行一次，错误原样返回，发生 panic 时释放分区并继续传播。不要在回调里等待同一分区的另一个任务。
- 互斥只对当前进程内的同一份分区表有效。各分区和副本共用相同的逻辑订阅名及事务回执表。调整路由键、分区数或切回串行前，暂停接收，排空并核对旧前缀内的在途、延迟任务和死信。热门键仍可能排队，按数据库连接预算和实际键分布选择分区数。

**选择分区数时同时测分散键和热点键。** 例如 12 个并发任务可以先比较 8 和 16 个分区，保持[数据库连接预算](../data/database.md#为同步任务设置连接预算)不变。记录调用 `Do` 到进入回调的等待时间、提交时间和端到端 p99。若 12 个请求中有 9 个操作同一账户，增加分区只能减少它们和其他键的碰撞，这 9 个请求仍要串行执行。可以按账户限流，避免为追求并发把同一互斥键随机分散。每笔业务使用独立的消息 ID，重试时沿用原 ID。

### 同机 Redis 的连接方式

同一账户需要串行处理时，发布、领取、续租和确认的每次往返都会延长后续任务的等待。如果应用与 Redis 在同一台 Linux 主机，且 TCP 需要经过容器端口映射，可以对比 Unix 域套接字。保持相同的流、组名、订阅名、持久化策略和数据库连接池，分别测分区等待与任务总耗时。不要仅凭 Redis 的 PING 延迟判断效果。

先在 Redis 配置 `unixsocket` 和 `unixsocketperm`。为套接字使用受限目录，确认服务用户有目录搜索权及套接字写权限。容器间共享时挂载专用目录，在两侧核对实际的组 ID。保留 Redis 的认证和 ACL。

自建客户端时将 `redis.Options.Network` 设为 `"unix"`，`Addr` 填应用可见的套接字绝对路径。对于非幂等写入，设置 `MaxRetries: -1`。启动时用有超时的上下文调用 `client.Ping(ctx).Result()`，期望返回 `PONG` 且无错误。将同一客户端传给 `redisstream.Config.Client` 和 `reliable.Config.Redis`。创建方在消费退出、驱动关闭后关闭客户端。

固定路径不会自动跟随 Sentinel 切主。地址不可用时返回连接错误，先确认目标实例和已提交的业务记录。跨主机部署或需要自动发现新主库时，沿用下节的故障转移客户端。

## Redis Streams 接管与切主

`redisstream.Config.Idle` 默认 30 秒，最短 100 毫秒。驱动在续租和确认时同时核对消费组中的所有者和 Redis 记录的空闲时间。到达期限后，即使还没有其他消费者接管，原消费者也会收到 `redisstream.ErrLost`。停止当前处理，等待后续消费者重领。处理器应响应上下文取消。

Redis 已执行 `XACK` 后，响应仍可能在途中丢失。遇到确认错误，先从独立连接核对待确认列表、任务完成状态和数据库账目。普通流确认后仍可保留条目，独占流可在同一次脚本调用中删除条目。流长或待确认数本身都不能证明是否入账。若需要重放，保留相同订阅名、消息 ID 和内容，使用[同库事务回执](#为外部消息建立-mysql-事务回执)防止再次扣款。不要因确认报错就换新 ID 再写一次。

使用 Sentinel 时，将 `redis.NewFailoverClient` 创建的客户端传给驱动。连接错误可能中止本次 `Consume`，调用方应在旧调用退出后带退避地重启消费。已复制到新主库的待确认消息可在空闲期后重新领取。如果可靠队列已经记录完成，重领凭据只需确认。异步复制可能丢失未同步的消息或状态，切主后应按业务键核对外部结果。

可部署三个 Sentinel，将选举所需的客观下线票数设为 2，并为客户端提供全部三个地址。非幂等写入应关闭客户端自动重试（go-redis 的 `MaxRetries: -1`）。原持有者失去租约时停止业务，不再续租或确认。完成记录、业务结果与待确认消息均已复制且完成记录仍在保留期内时，可靠队列重新领取同一凭据只做确认。若业务已执行而完成记录尚未持久化，仍需下游按业务键去重。

自行接入消息系统时，使用 `queue.NewMessage` 构造消息，调用 `queue.Publisher.Publish` 投递。`queue.Driver` 提供消费和关闭接口。用 `reliable.Queue` 统一管理延迟与重试时，即使消息经 RabbitMQ 或 Kafka 传递，任务状态仍需 Redis 保存。为领取凭据单独配置消息目的地，避免与普通业务消息混用。
