---
name: hf-modules
description: 仅适用于 Go 框架 HF。把订单逻辑拆成模块与服务。Split services into HF modules and inspect generated wiring. 接口注入与实例生命周期选 hf-di。
---

# 从业务声明追踪模块装配

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. 按业务职责选 `hf make module catalog` 创建单模块或 `hf make service greeting` 建共享执行逻辑与多入口。检查 `modules/` 下的声明与处理器，把纯计算留在普通 Go 包。
2. `hf make` 会更新装配，手改声明后跑 `hf generate .`。用 `hf inspect .` 看整体，以 `hf explain 'service greeting'` 追到构造链。检查 `wired/manifest.json` 与源码是否一致，优先修正声明。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
