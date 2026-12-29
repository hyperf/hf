---
name: hf-api
description: 仅适用于 Go 框架 HF。自动核对实际路由和公开 API 契约。Audit HF route coverage against Swagger schemas and response resources. 新增路由实现选 hf-http。
---

# 对照路由、资源投影与 OpenAPI

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. 取 `hf describe routes --method GET --path /orders --json` 和 `./dist/app describe routes --method GET --path /orders --json` 比较构建时声明。单列运行时手动挂载、鉴权和实际响应。用 `resource.One`、`resource.Collection` 等投影公开字段，核实 JSON 包装层和可选字段。
2. 按服务填 `swagger.Operation` 的 Service、Method、Path、ID、Body 与 Responses，用 `swagger.Generate(service, version, ops...)` 生成 OpenAPI。只选同名服务，不自动扫描路由，查询参数和自定义行为单列。按方法加路径双向求差。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
