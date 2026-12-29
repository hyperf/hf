---
name: hf-commands
description: 仅适用于 Go 框架 HF。增加可从部署包执行的对账命令。Register an HF application command with help and explicit argument passthrough. 更新 hf 工具本身选 hf-cli。
---

# 把业务命令交付到应用二进制

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. 从 `hf make command 'report daily'` 看多词声明 `//hyperf:command report daily` 和处理函数，按业务替换输出、用法与参数检查。对账命令默认先读，真正写入前定义操作 ID 和重跑约束。用 `hf list --app`、`hf help --app report daily --dir .` 静态核对。
2. `hf run report daily hello` 从源码编译执行，`hf report daily` 不会分发到应用。用新版 `hf build .` 交付，检查 `./dist/app list --json`、`./dist/app serve -h` 和 `./dist/app help report daily`。帮助早于 main，包级初始化仍可能运行，避免在 init 连库。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
