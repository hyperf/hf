# 创建第一个服务

[开发手册](../README.md) · [安装](install.md) · [目录结构](structure.md) · [应用测试](testing.md)

用一个问候服务认识 HF。命令行和 HTTP 接收不同的输入，最后都会调用同一个 Go 方法。先确认终端能运行 `hf version`。

## 创建应用

在框架仓库外的工作目录执行。

~~~sh
hf new --preset minimal hello example.org/hello
cd hello
hf make service greeting
hf check .
go run . service greeting 你好
~~~

命令输出 `command:greeting:你好`。其中 `command` 来自调用上下文，`greeting` 是服务配置里的默认前缀，`你好` 是你传入的文本。

`hf make service` 已经生成并注册了命令、HTTP、RPC 和任务入口。打开 `modules/service_greeting/entry.go`，先找到 `Service.Execute`，再看 `Command` 和 `HTTP` 怎样把参数交给它。

## 查看服务入口

在 `hello` 目录中查找问候接口，再从业务子目录[查询命令用法](cli.md#从源码查询应用命令)。括号内切换目录不影响当前终端，查询后仍在应用根目录。首次构建时目录中应没有 `dist/`。

~~~sh
hf describe routes --method POST --path /services
(cd modules/service_greeting && hf help --app service greeting)
hf build .
./dist/app service greeting --help
./dist/app describe routes
~~~

第一条命令列出 `POST /services/greeting` 及对应的 Go 函数和位置。构建前后的两次帮助查询都能看到 `service greeting TEXT`。最后一条显示构建时声明的 HTTP 方法和路径。下文继续用 `go run .` 运行正在编辑的源码。若要更新之前构建的应用，先移走旧 `dist/`，再执行 `hf build .`。

## 启动 HTTP 服务

~~~sh
go run . serve 127.0.0.1:9501
~~~

看到 `LISTEN 127.0.0.1:9501` 后，打开第二个终端。

~~~sh
curl -fsS http://127.0.0.1:9501/healthz
curl -fsS --json '{"text":"你好"}' http://127.0.0.1:9501/services/greeting
~~~

第一个请求返回 `ok`。第二个请求返回如下 JSON。

~~~json
{"value":"http:greeting:你好"}
~~~

试着把文本改为只有空格。使用 `-i` 查看状态码，服务会返回 HTTP 422。

~~~sh
curl -i --json '{"text":"   "}' http://127.0.0.1:9501/services/greeting
~~~

## 改一次配置

在第一个终端按 Ctrl+C 停止服务。进入 `hello` 根目录，给这一次调用指定配置。

~~~sh
HF_CFG__SERVICES__GREETING__PREFIX=welcome go run . service greeting 你好
~~~

这次输出 `command:welcome:你好`。环境变量里的双下划线对应配置路径的层级。更多覆盖方式见[配置](../core/config.md)。

## 加一个自己的接口

新建目录 `modules/status`，将下面的内容保存为 `modules/status/entry.go`。

~~~go
package status

import (
    "net/http"

    "github.com/hyperf/hf/src/web"
)

//hyperf:route GET /status/{name}
func Show(req *http.Request) (web.Response, error) {
    return web.JSON(http.StatusOK, map[string]string{
        "name": req.PathValue("name"),
        "state": "ready",
    })
}
~~~

新增声明后，重新生成装配并启动应用。

~~~sh
hf generate .
hf explain 'GET /status/{name}'
go test ./...
go run . serve 127.0.0.1:9501
~~~

在第二个终端运行 `curl -fsS http://127.0.0.1:9501/status/shop`，应看到 `{"name":"shop","state":"ready"}`。应用启动后不会自动加载修改过的代码。只改函数体时，重新编译并启动即可。路由、依赖或切面声明变化后要先执行 `hf generate .`。

接下来可以[为新接口写测试](testing.md)，或查看[请求参数的校验方式](../web/request.md)。
