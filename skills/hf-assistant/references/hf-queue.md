# 注册任务与可靠消费

异步发送订单通知？代理选型选 [hf-brokers](hf-brokers.md)。

Dispatch HF jobs, handle retries and reconcile dead letters.

## 实施步骤

1. `hf make job welcome` 和 `hf make consumer inbox` 分别看任务声明及消费入口，`hf list --app` 核对项目命令。普通 `jobs publish` 配 `jobs work`，需持久化尝试次数及死信时用 `jobs dispatch` 配 `jobs run`。接受入队与处理完成分开报告。
2. 业务提交后才返回 nil，永久错误用 `queue.Permanent(err)`。同一 ID 加业务内容校验去重，重放前核实外部结果。同步等待任务时可共享 `queue.NewPartitions(8)` 限制同键并发，只在进程内互斥，碰撞不保证顺序。
3. 需要在业务提交后跨进程补发时，用 `go doc github.com/hyperf/hf/queue/outbox.Store.Relay` 核对运行时。新版离线应用选 `database`、`orm`、`cache` 或 `service` 预设可获得 `queue/outbox`。联用 Redis Streams 选 `--with database,queue`。通过版本化迁移在业务库执行 `outbox.Schema`，启动应用不会自动建表。
4. 给任务稳定的业务 ID。用 `outbox.Enqueue(ctx, tx, msg)` 和业务写入一起提交或回滚。独立进程定期调用 `Store.Relay`，同时核对返回数量和错误。单一逻辑订阅者用 `Store.Wrap`，只在回调收到的 SQL 事务内完成业务效果。跨库和外部操作仍需独立幂等。

可靠队列嵌套 `Worker.Handle` 时，尝试次数、时限、重试间隔和死信以外层为准。确保中间件传递上下文及原任务 ID、名称和代次。清理失败单独记录，自定义驱动使用 `queue.IsPermanent` 判断永久失败。核对暂错叠加释放 `ErrPermanent` 仍可重试，业务提交后释放出错不重做。

RabbitMQ 与 NSQ 发布若匹配 `queue.ErrPublishUnknown`，复用原业务 ID 对账，分开记录明确拒收与确认丢失。传输超时不会自动重发。

构造函数接收 `queue.Publisher` 时可在测试里传 `fake.NewPublisher(errBusy, nil)`，验证第一次失败、第二次成功和第三次超额。待并发调用完成，调用 `Verify()` 检查预设是否恰好用完。业务吞掉超发错误时仍可用 `errors.Is(err, fake.ErrUnexpectedCall)` 判断。取消、无效消息不消耗预设，无预设时不限次。用 `Attempts()` 核对每次尝试与错误，用 `Published()` 核对被接受的消息。需要测试消费时，把消息交给真实 `Worker.Handle`，见[重试示例](example-queue.md)。持久化和确认另用隔离代理验证。

通过 `queue.Register` 绑定普通任务时只传业务值。追踪任务用独立目的地，消费端在持久层核对原始信封后，通过 `JobHandler` 交给 Worker。格式错配要查真实业务字段、死信及 ACK，不能只看处理函数的返回值。

`starter/tasks.NewExclusive` 只用于 Redis 7 及以上的独占票据流。结果保留期须覆盖成功记录保留期。任一记录还在时，同值重投不重做，异值冲突。两者都过期后才能复用 ID。旧 `tasks.New` 的结果永久保留。

审批绑定死信代次时，先核对 `go doc github.com/hyperf/hf/queue/outbox.Store.ReplayAt`。传入审批时保存的 ID 和代次，只能推进当前代的 `dead` 或 `exhausted`。旧 `Replay` 和 `shop replay` 仍按 ID 操作。

`async` 只用于 `order.changed` v1 的订单互操作。进程内工作选 `task`，跨进程按 `queue.Driver` 选择传输，用 `queue/redisjob` 保存 Redis 作业状态和重试计划。票据仍由 `queue.Driver` 投递。旧 `queue/reliable` 与新入口共享类型和存储格式。若应用固定到旧版本，可继续使用原导入。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/queue.NewPartitions`，核对进程内分区并发限制，另查实际消费命令。

在隔离 MySQL 和 Redis 上验证事务 Outbox。写入后回滚应无待发记录。模拟保存点失效，验证同一 `tx` 上的 `outbox.Enqueue` 被拒绝，用独立连接核对业务表和 `hf_jobs` 均无新增记录。另一次提交后、发布前退出，重启中继应补发。模拟确认丢失和重投，逐笔核对本库业务效果和 `hf_jobs` 的 `done` 状态。

按手册“核对投递和消费”在发布后、调用 `Worker.Handle` 前确认业务状态未变。同一业务键和内容重复送达只生效一次，内容冲突返回永久错误。让处理器误投自身任务，核对发布次数不增加。进程内去重在重启后失效，跨进程复验使用事务 Outbox。

## 场景一 · 重复通知

- 前置 含 queue 的独立副本，执行过 `hf make service greeting` 并构建，独享 Redis 前缀。
- 操作 在单独终端启动 `./dist/app jobs run`，两次执行 `./dist/app job greeting order-1 hello | ./dist/app jobs dispatch`，查询 `./dist/app jobs status order-1`。
- 预期 核对同 ID 记录、最终 done 和消费进程目录内的结果。业务唯一键另验。出现重复副作用时按 [hf-queue-recovery](hf-queue-recovery.md) 对账。
- 失败与清理 终止消费者并等待排空，清除测试前缀及结果文件。

## 场景二 · 毒消息与退出

- 前置 可靠队列中有合成任务，处理器可返回永久错误或阻塞等待取消。
- 操作 投递失败样本，查 `./dist/app jobs dead`，向阻塞处理中的消费者发送 SIGTERM。
- 预期 永久失败入死信，取消能退出，未确认工作可按状态与代次追查。
- 失败与清理 不直接重放。核实副作用和当前代次，恢复处理器，清理隔离任务。

## PHP 对照边界

- 部分迁移 · `hyperf/async-queue`

主线手册 · [异步队列](https://github.com/hyperf/hf-docs/blob/main/services/queue.md)
