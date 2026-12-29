# 服务注册与发现

[开发手册](../README.md) · [RPC 服务与客户端](rpc.md) · [部署与停机](deployment.md)

服务提供方把自己的可访问地址注册到 Consul 或 Nacos。调用方按照服务名获取健康节点，交给 `discovery.Pool` 做平滑加权轮询。一个节点池只管理一个服务的一种协议，同一进程内的多个请求可以共享。

## 先验证选址

若节点地址来自配置文件，可以直接使用 `pool.Replace` 提交完整列表，无需注册中心。将下列代码放到应用的 `modules/app/nodes.go`，执行 `hf generate .` 和 `go run . nodes show` 即可观察分配。示例只输出地址，不发送请求。

~~~go
package app

import (
	"context"
	"strings"

	"github.com/hyperf/hf/src/discovery"
)

//hyperf:command nodes show
func ShowNodes(_ context.Context, _ []string) (string, error) {
	pool := discovery.New()
	if err := pool.Replace([]discovery.Node{
		{URL: "http://127.0.0.1:19504/rpc", Weight: 2},
		{URL: "http://127.0.0.1:19505/rpc", Weight: 1},
	}); err != nil {
		return "", err
	}
	var urls []string
	for range 3 {
		node, err := pool.Next()
		if err != nil {
			return "", err
		}
		urls = append(urls, node.URL)
	}
	return strings.Join(urls, "\n"), nil
}
~~~

预期三个端口依次为 `19504`、`19505`、`19504`。节点权重为 0 时按 1 处理。同一列表中地址必须唯一。重复提交相同的节点列表会保留轮询进度。

## 在 Consul 注册并调用服务

以下示例沿用 [RPC 教程](rpc.md) 创建的 `api` 项目，依赖 `hf make rpc billing` 生成的 `modules/rpc_billing`。准备一套在本机 `127.0.0.1:8500` 运行的独立开发用 Consul。为了能分别观察上线和下线，示例将注册做成独立命令。正式部署时，应把注册句柄交给提供服务的进程管理。

将以下文件保存为 `modules/app/registry.go`。若你的 Go 模块名不同，请修改 `example.org/api` 导入前缀。

~~~go
package app

import (
	"context"
	"time"

	"example.org/api/modules/rpc_billing"
	"github.com/hyperf/hf/src/discovery"
	"github.com/hyperf/hf/src/rpc"
)

func localConsul() (*discovery.Consul, error) {
	return discovery.NewConsul(discovery.Config{
		Endpoint: "http://127.0.0.1:8500",
		Protocol: "jsonrpc-http",
	})
}

//hyperf:command billing announce
func Announce(ctx context.Context, _ []string) (string, error) {
	c, err := localConsul()
	if err != nil {
		return "", err
	}
	reg, err := discovery.RegisterScoped(ctx, c, discovery.Instance{
		Service: "billing", ID: "billing-local-a",
		Node: discovery.Node{URL: "http://127.0.0.1:19504/rpc", Weight: 2},
	})
	if err != nil {
		return "", err
	}
	<-reg.Done()
	return "", reg.Close()
}

//hyperf:command billing call
func CallBilling(ctx context.Context, _ []string) (string, error) {
	c, err := localConsul()
	if err != nil {
		return "", err
	}
	pool := discovery.New()
	if err := pool.Refresh(ctx, c, "billing"); err != nil {
		return "", err
	}
	client := &rpc.Client{
		Timeout: 2 * time.Second,
		Next: func() (string, error) {
			node, err := pool.Next()
			return node.URL, err
		},
	}
	out, err := rpc_billing.Call(ctx, client, rpc_billing.Request{Text: "invoice-42"})
	return out.Text, err
}
~~~

停止旧服务，在第一个终端进入 `api` 目录，构建后启动。

~~~bash
hf generate .
go build -o service .
./service serve 127.0.0.1:19504
~~~

第二个终端进入同一目录，确认应用就绪，再启动注册命令。

~~~bash
curl -fsS http://127.0.0.1:19504/readyz && ./service billing announce
~~~

等 Consul 健康检查通过，在第三个终端运行 `./service billing call`，预期输出 `invoice-42`。在第二个终端按 Ctrl+C，等待注销完成。若没有其他健康实例，再次调用会收到 `discovery.ErrNoNodes`。此时仍可直接访问原 HTTP 服务。最后停止第一个终端的服务。

## 持续更新节点池

`Refresh` 适用于一次性查询。常驻客户端可在启动时刷新一次，然后把同一个池交给 RPC 客户端和订阅循环。为每个池启动一个更新循环，由应用负责取消上下文并等待退出。

| 更新方式 | 调用 | 错误处理 |
| --- | --- | --- |
| Consul 阻塞查询 | `c.Watch(ctx, "billing", pool, 2*time.Second, report)` | 保留最近有效列表，通过 `report func(error)` 报告错误，退避后继续 |
| 通用定时轮询 | `pool.Watch(ctx, resolver, "billing", 5*time.Second)` | 遇到第一个错误就返回，由调用方决定何时重启、何时停止使用旧数据 |

Consul 客户端默认 HTTP 超时为 4 秒。自定义超时时要大于阻塞等待时长加上该时长的 1/16。错误回调同步执行，应尽快返回。有效的空结果会立即清空节点池，注册中心请求失败则保留旧地址。应用需要监控连续失败时间，必要时通过 `pool.Replace(nil)` 停止向过期节点分配流量。

## 注册中心配置与下线

同时上线多个实例时，用 [`RegisterGroup` 管理整组的回滚与注销](governance.md#一组服务共同启动和退出)。

- `Endpoint` 填注册中心的 HTTP 或 HTTPS 根地址，不附加 API 路径。`Node.URL` 则应填消费方可达的完整服务地址，含端口和 RPC 路径。跨容器部署要换成可路由地址。样例的回环地址仅适合本机。
- Consul 的 `Config.Token` 用于 ACL。实例 ID 在同一个代理内须唯一。内置 TCP 检查只能确认端口可连接，应用需自行判断业务是否就绪。
- Nacos 使用 `discovery.NewNacos`、HTTP v1 临时实例、5 秒心跳。配置 `Group` 和 `Namespace` 选择分组与命名空间。实例地址使用 IP，默认分组为 `DEFAULT_GROUP`。当前适配器不接受 Consul 的 `Token` 选项。
- `RegisterScoped` 同步注册，成功后保持注册直至父上下文取消、心跳失败或显式调用 `reg.Close()`。使用进程级上下文，避免把短请求的上下文传入。`Close` 等待一次注销完成，合并返回心跳与注销错误，注销使用单独的 3 秒超时。
- 上线时先启动监听并确认业务就绪，再注册。下线时先注销，留出客户端更新节点的时间，再排空服务。注册中心写入超时的结果可能不确定，复用实例 ID 前应查询并确认实际状态。
