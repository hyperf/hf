# 从声明到可访问的路由

新建带路径参数的订单查询接口？公开契约核对选 [hf-api](hf-api.md)。

Build HF HTTP routes, groups and reverse links.

## 实施步骤

1. 先用 `hf describe routes --method GET --json` 核对已有路径。新版骨架已声明 `GET /`，自定义首页请修改已有处理器，避免重复注册。
2. 参考 `hf make api users`，用 `//hyperf:route GET /orders/{id}` 标注处理器，`strconv.ParseUint(r.PathValue("id"), 10, 64)` 校验编号。`hf generate .` 后用 `hf describe routes --method GET --path /orders --json` 查声明位置。
3. 命名路由用 `web.NamedGroup` 和 `web.NewRouter`，合并到唯一的 `*web.Router` 提供器。`Router.URL` 传原始参数，处理文本时路径仅解码一次。运行时手工挂载的路由要发请求核实，测试分层选 [hf-testing](hf-testing.md)。

部分更新先核对应用依赖中的 `web.Optional`。`hf make request --patch product` 创建 `modules/request_product/entry.go`，仍需显式注册路由并传入业务授权函数。用 [HTTP 示例](example-http.md) 验证 PATCH 路由、[请求校验](hf-validation.md)和显式传入的 `false`。

4. 受管服务读取时限含正文，写入时限从读完请求头起算。长上传同时调整两项，流式响应宜使用单独监听器并显式管理写入时限。用真实连接检查断开与清理，`httptest.ResponseRecorder` 无法验证网络期限。

受管应用由 `kernel` 调用 `httpserver.ServeWithTimeouts`，无需重复启动监听器。自建监听器用 `httpserver.Serve` 时仅设置 5 秒请求头时限。需要读、写和空闲时限时，查 `go doc github.com/hyperf/hf/httpserver.ServeWithTimeouts`，显式传入 `httpserver.HTTPTimeouts`。旧版 `application.Serve` 继续可用。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/web.Router.URL`，核对命名、路径参数和查询串分别需要的类型。

按手册“核对路由和 OpenAPI 文档”给商品预览接口发送合法 JSON、缺字段、坏 JSON、超长请求体和错误媒体类型，分别核对 200、422、400、413、415。再用 [hf-api](hf-api.md) 比对路径参数、必填字段和响应内容。

## 场景一 · 订单查询

- 前置 保留默认首页的新版 minimal 副本，处理器对合法编号返回 JSON，非法编号返回 400。
- 操作 启动 `hf serve 127.0.0.1:18002`，先用 `curl -i http://127.0.0.1:18002/` 查首页，再用 `curl -i http://127.0.0.1:18002/orders/42`，再换成 abc、未注册路径和 POST。
- 预期 首页返回 200 和 JSON `{"method":"GET","message":"Hi, HF."}`。其余请求依次核对 200 与 id、400、404 和 405，方法不匹配时处理器不执行。
- 失败与清理 看是否被全局鉴权拦截，停止服务。

## 场景二 · 命名冲突和转义

- 前置 独立测试路由含 `/shop/{sku}`。
- 操作 `web.NewRouter` 追加同方法的 /shop/{id}，去重后给 `Router.URL` 传 A 空格 42、点段和含斜杠的值。
- 预期 重叠被拒，正常链接含 `A%2042`，非法段返回错误。
- 失败与清理 定位同名或重叠模式，撤回测试项并复查正向请求。

## PHP 对照边界

- 部分迁移 · `hyperf/http-server`

主线手册 · [路由](https://github.com/hyperf/hf-docs/blob/main/web/routing.md)
