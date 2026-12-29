---
name: hf-dev
description: 仅适用于 Go 框架 HF。开发时怎么同时跑服务与任务？Run HF dev with a companion worker and diagnose hot reload. 生产启动与停机选 hf-deployment。
---

# 本地开发进程与重建

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. 确认 `hf list --app` 中存在伴随命令，再选 `hf dev --with 'jobs run'` 消费可靠任务或 `--with 'jobs work'` 消费普通任务。单次服务用 `hf serve 127.0.0.1:8080`，任意子进程监听用 `hf watch . -- go test ./...`，不混用三套启动逻辑。
2. 跟踪源码、模板、模块文件和有效配置目录的 JSON 变更。环境变量变化需重启工具。初次编译失败直接退出，重建失败看旧进程是否仍服务。成功编译后先停旧再启新，不能假定零中断。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
