# RPC 服务与客户端

[开发手册](../README.md) · [服务注册与发现](discovery.md) · [指标与追踪](observability.md)

在已有 HTTP 应用中提供跨服务接口，先从 JSON-RPC 开始。服务端用一个 `POST /rpc` 路由接收请求，根据请求体的 `method` 选择方法。客户端和服务端可以共享 Go 请求与响应类型。若已有 Protobuf 契约，可直接接入文末的 gRPC 适配器。

## 创建服务

~~~bash
hf new --with rpc,metrics api example.org/api
cd api
hf make service greeting
hf make rpc billing
hf check .
hf build .
./dist/app serve 127.0.0.1:19504
~~~

- `--with rpc` 提供 JSON-RPC 服务器、`/rpc` 路由和 `/app/ping` 方法。`metrics` 启用观测。
- `hf make service greeting` 生成可由 HTTP、RPC、命令和任务共用的业务逻辑。其 RPC 方法名为 `/greeting/run`。
- `hf make rpc billing` 生成独立的 `/billing/echo` 方法及配套客户端。新方法复用已有的 `*rpc.Server`。

在另一终端进入 `api` 目录。第一条命令通过生成的客户端发起调用，第二条展示实际请求格式。

~~~bash
./dist/app rpc billing http://127.0.0.1:19504/rpc '深圳 42'
curl -sS http://127.0.0.1:19504/rpc \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","method":"/greeting/run","id":1,"params":{"text":"你好"}}'
~~~

第一条输出 `{"service":"billing","text":"深圳 42"}`。第二条响应的 `result.value` 为 `rpc:greeting:你好`，`id` 与请求一致，`context` 包含关联信息。服务地址必须包含 `/rpc` 路径。示例没有身份认证，部署前请为 RPC 入口配置鉴权和按方法授权。

## 定义类型化方法

将以下代码写入 `modules/app/quote.go`。示例只查一件商品的库存，调用失败时用 RPC 错误码表达原因。

~~~go
package app

import (
	"context"
	"github.com/hyperf/hf/src/rpc"
)

type StockRequest struct {
	SKU string `json:"sku"`
}

type StockResult struct {
	Available int `json:"available"`
}

//hyperf:rpc /stock/find
func FindStock(ctx context.Context, in StockRequest) (StockResult, error) {
	if err := ctx.Err(); err != nil {
		return StockResult{}, err
	}
	if in.SKU != "A1" {
		return StockResult{}, &rpc.Error{Code: -32004, Message: "Unknown SKU"}
	}
	return StockResult{Available: 12}, nil
}

func QueryStock(ctx context.Context, client *rpc.Client, sku string) (StockResult, error) {
	return rpc.Invoke[StockRequest, StockResult](
		ctx, client, "/stock/find", StockRequest{SKU: sku}, true,
	)
}
~~~

停止旧服务，在项目目录执行 `hf generate .`，然后用 `go run . serve 127.0.0.1:19504` 启动更新后的服务。用位置参数调用，预期 `result.available` 为 12。

~~~bash
curl -sS http://127.0.0.1:19504/rpc \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":"req-1","method":"/stock/find","params":["A1"]}'
~~~

`//hyperf:rpc` 将方法交给装配器注册。手工装配时，在启动期间调用 `rpc.Register(server, "/stock/find", FindStock)` 即可，避免重复注册相同方法名。类型化契约遵循以下规则。

- 请求和响应为结构体。使用导出的非嵌入字段，逐个写明唯一的 `json` 字段名。支持字符串、布尔、数值和嵌套值结构体。
- 参数均为必填。命名参数严格区分大小写，位置参数按字段声明顺序匹配。嵌套结构体始终使用 JSON 对象。缺失、额外、重复或值为 `null` 的字段会被拒绝。
- 业务需要可空字段、自定义编码或动态 JSON 结构时，可通过 `Server.Handle` 接收原始参数并自行验证。该入口处理单次请求，需要字符串或整数 `id`，不支持批量请求和通知。

## 超时与错误

`rpc.Client.Next` 每次尝试都要返回可信的完整端点，可连接[动态节点池](discovery.md)。生成的 `rpc billing` 客户端默认只尝试一次，超时为 2 秒。`rpc.Invoke` 的最后一个参数表示操作是否幂等，只有能够安全重试时才传 `true`。重试次数通过 `client.Policy.Attempts` 设置，包含第一次尝试。多次尝试和退避共用同一个时间预算。

| 看到的结果 | 应检查的内容 |
| --- | --- |
| HTTP 413 或 415 | 检查请求大小及 `Content-Type`。RPC 消息上限为 1 MiB，Web 层还可能设置更小的限制 |
| HTTP 200 且有 `error` | 读取 RPC 错误。未知方法为 `-32601`，参数错误为 `-32602`，超时为 `-32001` |
| `errors.As(err, &remote)`，其中 `remote` 为 `*rpc.Error` | 根据 `remote.Code` 分支处理。只将允许公开的错误信息放入 `rpc.Error` |
| `errors.Is(err, rpc.ErrProtocol)` | 核对响应 ID、版本和字段类型，检查两端契约是否一致 |

客户端对标记为幂等的操作，可在策略允许时重试部分传输错误及 HTTP 502、503、504。业务错误和契约不匹配应直接处理。调用方取消不会撤销下游已提交的操作。

## TCP 与 gRPC

`rpc.Server.ServeTCP` 可以把已注册的 JSON-RPC 方法暴露在独立的长度前缀 TCP 监听器上，需设置连接数上限和空闲超时。每条连接顺序处理请求，客户端用 `rpc.Exchange` 收发一条消息。HTTP 骨架不会自动开放 TCP 端口。

使用 gRPC 时，项目需要引用包含 `src/grpc` 的完整框架模块和 grpc-go。默认骨架随附的精简运行时不含该包。保留 `.proto` 生成的原生客户端和注册函数，使用框架的 `grpc.NewClient`、`grpc.NewServer` 创建连接与服务端，分别配置传输凭据。一元调用的默认超时为 3 秒，单条消息默认为 4 MiB。连接可复用，使用完毕由持有方关闭。

流式调用需显式为客户端安装 `StreamClient` 拦截器、服务端安装 `StreamServer(maxLifetime)`，并给客户端调用上下文设置截止时间。`CloseSend` 只关闭发送方向，仍需读取到 EOF 或终止状态，或主动取消上下文。服务停机可通过 `grpc.Serve` 等待活动请求并按宽限期退出。
