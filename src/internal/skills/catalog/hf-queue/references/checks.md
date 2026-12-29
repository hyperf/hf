# 注册任务与可靠消费的验证

在目标版本运行 `go doc github.com/hyperf/hf/src/queue.NewPartitions`，核对进程内分区并发限制，另查实际消费命令。

## 场景一 · 重复通知

- 前置 含 queue 的独立副本，执行过 `hf make service greeting` 并构建，独享 Redis 前缀。
- 操作 在单独终端启动 `./dist/app jobs run`，两次执行 `./dist/app job greeting order-1 hello | ./dist/app jobs dispatch`，查询 `./dist/app jobs status order-1`。
- 预期 核对同 ID 记录、最终 done 和消费进程目录内的结果。业务唯一键另验。出现重复副作用时按 hf-queue-recovery 对账。
- 失败与清理 终止消费者并等待排空，清除测试前缀及结果文件。

## 场景二 · 毒消息与退出

- 前置 可靠队列中有合成任务，处理器可返回永久错误或阻塞等待取消。
- 操作 投递失败样本，查 `./dist/app jobs dead`，向阻塞处理中的消费者发送 SIGTERM。
- 预期 永久失败入死信，取消能退出，未确认工作可按状态与代次追查。
- 失败与清理 不直接重放。核实副作用和当前代次，恢复处理器，清理隔离任务。

## PHP 对照边界

- 部分迁移 · `hyperf/async-queue`
