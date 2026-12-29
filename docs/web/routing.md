# 路由

[开发者手册](../README.md) · [请求](request.md) · [响应](response.md) · [中间件](middleware.md)

用 `//hyperf:route` 公开一个处理函数。需要按名称生成链接、统一添加前缀或给一组路由配置中间件时，在同一应用中提供 `*web.Router`。两种入口都接收标准库的 `*http.Request`。

## 注册第一个接口

以下 Web 示例可以逐个放入 `minimal` 项目的 `modules/app` 包。先[安装 hf](../quick-start/install.md)，再到工作目录运行以下命令。目标目录 `shop` 应尚未创建。

~~~bash
hf new --preset minimal shop example.com/shop
cd shop
~~~

创建 `modules/app/products.go`。请求对象是第一个参数，后面的 `*Application` 由容器注入，来自模板的 `base.go`。

~~~go
package app

import (
    "net/http"
    "strconv"

    "github.com/hyperf/hf/src/web"
)

//hyperf:route GET /products/{id}
func Product(r *http.Request, app *Application) (web.Response, error) {
    id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
    if err != nil || id == 0 {
        return web.Response{}, &web.HTTPError{Status: 400, Message: "invalid id"}
    }
    return web.JSON(200, map[string]any{"app": app.Name, "id": id})
}
~~~

修改路由声明或注入参数后，在应用根目录重新生成装配代码，再启动服务。

~~~bash
hf generate .
hf describe routes --method GET --path /products
hf explain 'GET /products/{id}' .
go run . serve 127.0.0.1:19503
~~~

另开终端请求 `curl -i http://127.0.0.1:19503/products/42`。应收到 200，响应包含 `"id":42`。将编号换成 `abc` 会得到 400。`hf explain` 使用声明中的模板路径，实际请求使用具体编号。

`hf describe routes` 适合从路径找到声明位置。若部署目录只有二进制，用 `./dist/app describe routes --json` 查看构建时的路由清单。也可加 `--path /products --method GET` 只查该路径及其子路径的 GET 路由。两种查询都只覆盖 `//hyperf:route`，下面通过 `web.Router` 在运行时挂载的分组需用实际请求验证。详见[路由筛选与输出](../quick-start/cli.md#查看命令与装配)。

## 命名路由和反向生成链接

将以下代码保存为 `modules/app/shop.go`。`NamedGroup` 为组内路由统一加上 `/shop`。`Router.URL` 直接生成站内相对地址，便于入口路径变化时同步更新链接。

~~~go
package app

import (
    "net/http"
    "net/url"

    "github.com/hyperf/hf/src/web"
)

//hyperf:provide
func ShopRoutes() (*web.Router, error) {
    pages := web.NamedGroup("/shop", nil, web.NamedRoute{
        Name: "shop.show",
        Route: web.Route{
            Method: "GET", Pattern: "/{sku}",
            Handle: func(r *http.Request) (web.Response, error) {
                sku, err := url.PathUnescape(r.PathValue("sku"))
                if err != nil {
                    return web.Response{}, &web.HTTPError{Status: 400}
                }
                return web.Text(200, sku), nil
            },
        },
    })
    return web.NewRouter(nil, pages...)
}

//hyperf:route GET /featured
func Featured(_ *http.Request, rt *web.Router) (web.Response, error) {
    path, err := rt.URL("shop.show", map[string]string{"sku": "A 42"},
        url.Values{"from": {"home"}})
    if err != nil {
        return web.Response{}, err
    }
    res := web.Text(http.StatusFound, "")
    res.Headers.Set("Location", path)
    return res, nil
}
~~~

重新生成并重启后，访问 `/featured` 将得到 302，`Location` 为 `/shop/A%2042?from=home`。跟随重定向会看到 `A 42`。请求中的 `PathValue` 保留转义，处理文本时只解码一次。向 `URL` 传入原始文本，提前转义会导致百分号再次编码。多传或漏传参数、空值、点段、斜杠或反斜杠都会返回错误。

## 路由匹配规则

| 场景 | 行为 |
| --- | --- |
| 动态路径 | `{id}` 必须占满一个非空段。同一路径中不允许重复参数名。可选段应拆成多条路由，格式检查放在处理函数中 |
| 普通路由 | 相同方法下 `/users/{id}` 和 `/users/{name}` 冲突。若同时使用 `/users/list` 与 `/users/{id}`，在 `web.NewServer` 的路由切片中应先放静态路径 |
| 命名路由 | 同名或同方法下存在重叠路径时构造失败，与已有路由重叠时挂载失败。可使用 `/users/by-id/{id}` 和 `/users/list` 避免歧义 |
| 请求方法 | 显式 `HEAD` 优先，否则可回退到 `GET`。路径匹配但方法不匹配时返回 405 和 `Allow`，找不到路径时返回 404 |
| 路径分组 | `web.Group` 和 `web.NamedGroup` 直接拼接路径，前缀末尾和子路径开头只留一个斜杠。`/shop` 与 `/shop/` 不等价 |

在已有 Go 服务中，也可以直接把 `web.NewServer` 返回的 `*web.App` 用作 `http.Handler`。传入 `web.Options` 时需要事件分发器（如同模块 `src/event` 的 `event.New()`）和正数 `MaxJSONBytes`。要合并命名路由，先用 `rt.Mount(opts)` 取得新配置，再调用 `web.NewServer`。通过 `hf` 生成的应用会自动完成这两步。
