# 明确输入来源、授权和关联规则

表单与 JSON 同名字段为什么校验不同？路由鉴权链选 [hf-middleware](hf-middleware.md)。

Bind HF JSON or form requests and validate nested fields.

## 实施步骤

1. `hf make request note` 后显式调用生成的 Bind，填入授权函数，缺省拒绝。扁平输入用 `web.Bind` 和 `bind:"path,id"` 等标签，正文仅选 json 或 form 一种。`web.Inputs(r)` 查询存在性，勿把缺失、空串、零混作一个值。
2. 嵌套对象用 `web.BindJSON` 配合 `validation.FormRequest`。`lines.*.address` 上 `validation.RequiredIf("lines.*.delivery", "ship")` 关联同一行。全局大小限制之外另设端点上限。

3. 对扁平 JSON 的 PATCH 输入，先用 `go doc github.com/hyperf/hf/web.Optional` 确认版本。用 `hf help make request` 核对 CLI 后，可执行 `hf make request --patch product`。在处理器中显式调用 `request_product.Bind(r, authorize)`，缺少授权默认拒绝。旧依赖缺少 `web.Optional` 时保留已有模块，不自动升级。

   `bind:"json,enabled,optional"` 允许省略，`web.Optional[bool]` 的 `Get()` 保留是否传入。只对需要清空的字段用 `web.Optional[*string]`，校验允许空值时设 `Nullable: true`。条件必填规则仍生效。不要用包装类型做响应或模型字段。
4. 检查资源、字段和清空权限，按白名单取出已传字段。空变更集跳过写入和通知。`UpdateColumns` 只按主键更新。用 [仓储条件更新](hf-database.md) 的 `UpdateColumnsWhere` 同时检查租户、软删除和预期版本。需要模型事件时合并到副本后用 `UpdateDirty`。

若 `hf help make request` 列出 `--pkg`，可用 `hf make request --patch --pkg productpatch product`，在处理器中导入 `modules/productpatch` 并调用 `productpatch.Bind`。保留原有授权与字段存在性检查。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/validation.FormRequest`，确认 Authorize 和校验规则从哪个入口调用。

## 场景一 · 同名输入冲突

- 前置 路径含 id，正文只有必填 title，显式授权通过。
- 操作 给路径 /orders/42 分别发送合法 `{"title":"A"}`、额外 id、空标题和错误数字类型，再按表单类型测试独立 form 入口。
- 预期 合法输入取得路径编号。未知键与类型错误为 400，空标题违反 Required 为 422，失败均不进入业务。
- 失败与清理 核对 Content-Type、标签和重复标量，清空计数。

## 场景二 · 嵌套授权

- 前置 给处理器增加写入计数器，配置上述关联规则。
- 操作 两行分别为 pickup 和 ship，仅首行有地址。再提交合法数据但让 `Authorize` 拒绝。
- 预期 只报告第二行地址缺失。拒绝请求返回 403，写入均为零。
- 失败与清理 检查通配符数量及规则定义错误，恢复授权函数。

## PHP 对照边界

- 部分迁移 · `hyperf/validation`

主线手册 · [请求与输入校验](https://github.com/hyperf/hf-docs/blob/main/web/request.md) · [数据校验](https://github.com/hyperf/hf-docs/blob/main/core/validation.md) · [生成中间件、请求校验、切面和监听器](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md)
