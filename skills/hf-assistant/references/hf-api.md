# 对照路由、资源投影与 OpenAPI

自动核对实际路由和公开 API 契约？新增路由实现选 [hf-http](hf-http.md)。

Audit HF route coverage against Swagger schemas and response resources.

## 实施步骤

1. 取 `hf describe routes --method GET --path /orders --json` 和 `./dist/app describe routes --method GET --path /orders --json` 比较构建时声明。单列运行时手动挂载、鉴权和实际响应。用 `resource.One`、`resource.Collection` 等投影公开字段，核实 JSON 包装层和可选字段。
2. 按服务填 `openapi.Operation` 的 Service、Method、Path、ID、Body 与 Responses，用 `openapi.Generate(service, version, ops...)` 生成 OpenAPI。只选同名服务，不自动扫描路由，查询参数和自定义行为单列。按方法加路径双向求差。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/openapi.Operation`，按本版本支持的字段设计差异检查。旧项目若只有 `swagger`，可沿用 `swagger.Operation` 和 `swagger.Generate`。

按手册“核对路由和 OpenAPI 文档”独立维护预期 JSON，将生成结果和真实 HTTP 响应分别与预期比较。用重复的路径参数和不存在的必填字段验证生成会失败。非空白等未表达的约束保留请求反例。

## 场景一 · 对齐订单资源

- 前置 一条 GET /orders/{id} 及一条内部路由，提供正常和缺失样本。
- 操作 构造唯一 ID、200 与 404 的 Operation，调用 `openapi.Generate("orders", "1", ops...)`，解码后逐字段对照真实响应。
- 预期 路径参数必填，核清参数实际解析类型与契约差异，内部接口排除有依据。
- 失败与清理 核对服务名和响应包装，丢弃临时契约。

## 场景二 · 防止假覆盖

- 前置 已有可比路由表与手写契约。
- 操作 漏掉一种方法和 404，用测试比较器求差，再给 `openapi.Generate` 两条同 ID 操作。
- 预期 比较器报告漏项，重复 ID 生成失败，不能用空 paths 当通过。
- 失败与清理 恢复原清单，重新生成仅在临时目录核对。

## PHP 对照边界

- 部分迁移 · `hyperf/resource`、`hyperf/swagger`

主线手册 · [路由](https://github.com/hyperf/hf-docs/blob/main/web/routing.md)
