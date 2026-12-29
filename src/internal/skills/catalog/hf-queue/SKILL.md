---
name: hf-queue
description: 仅适用于 Go 框架 HF。异步发送订单通知。Dispatch HF jobs, handle retries and reconcile dead letters. 代理选型选 hf-brokers。
---

# 注册任务与可靠消费

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. `hf make job welcome` 和 `hf make consumer inbox` 分别看任务声明及消费入口，`hf list --app` 核对项目命令。普通 `jobs publish` 配 `jobs work`，需持久化尝试次数及死信时用 `jobs dispatch` 配 `jobs run`。接受入队与处理完成分开报告。
2. 业务提交后才返回 nil，永久错误用 `queue.Permanent(err)`。同一 ID 加业务内容校验去重，重放前核实外部结果。同步等待任务时可共享 `queue.NewPartitions(8)` 限制同键并发，只在进程内互斥，碰撞不保证顺序。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
