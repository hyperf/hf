# JSON-RPC 与 PHP Hyperf multiplex 服务

把已有服务暴露为 JSON-RPC？protobuf 服务选 [hf-grpc](hf-grpc.md)。

Generate HF JSON-RPC methods and verify HTTP, TCP and multiplexed framing.

## 实施步骤

1. 在含 rpc 的应用执行 `hf make rpc billing`，核对 `/billing/echo`。`//hyperf:rpc` 与手工 `rpc.Register` 二选一。业务错误只返回可公开的 `*rpc.Error`，`rpc.Invoke` 的幂等标记控制能否安全重试，全部尝试共享预算。
2. HTTP 与 `Server.ServeTCP` 分开启动。后者按长度前缀顺序处理，用 `rpc.Exchange`。需并发乱序时另配支持请求编号的对端和 `wire.NewMux`，两种帧不可混接。从 `github.com/hyperf/hf/rpc/wire` 导入，旧运行时仍用 `protocol.NewMux`。
3. PHP Hyperf 的 `multiplex.default` 客户端连接独立的 `rpc.NewMultiplexServer`。按路径注册处理器，自行解码 `Data` 并筛选可透传的 `Context`。为 `ServeTCP` 设置连接上限、每连接并发上限及读写期限，处理器须响应取消。只兼容 JSON 分支。
4. 对成功和公开的 `*rpc.Error` 只在 `MultiplexResult.Context` 中返回允许传播的字段。内部错误或无上下文时应收到 `[]`。旧客户端确实需要时再用 `rpc.NewMultiplexServerWithOptions` 逐项允许缺少 ID、空值上下文、补路径斜线或映射协议错误。
5. Go 调用 PHP 时先核对 `Hyperf\RpcMultiplex\TcpServer` 的协议和路径。用 `wire.NewMux` 管理一条连接，通过 `Call` 发送含 `id`、`path`、`data` 的 JSON，按需传入 `extra` 和 `context`。逐次核对响应 ID 及 `result` 或 `error`，大整数业务标识按字符串传递。
6. 强类型 JSON-RPC 要按节点摘除和探测时，复用服务的 `*discovery.Pool`，用 `rpc.InvokeWithPool[In, Out]`。最后三个参数依次为幂等标记、节点池和退避函数。每次从池中选址，忽略 `Next`，先校验结果再回报节点。仅对可重放操作传 `true`。`InvokeWithPool` 和 `CallWithPool` 自动为每次调用记录选址历史。用 `pool.SetPreferDifferentNodeOnRetry(true)` 避让上次地址，或用 `pool.SetPreferUntriedNodesOnRetry(true)` 优先选择本次未尝试的完整 URL。不能单凭业务错误码 `-32002` 重放操作。启用快照时限后，退避期间到期且未续期时返回 `discovery.ErrStaleSnapshot`，不发送下一次请求。参见 [hf-governance](hf-governance.md)。

7. 通过 `app.HTTP` 提供 JSON-RPC 时调用 `app.BeginDrain()`。直接挂载 `*rpc.Server` 时另用 `srv.BeginHTTPDrain()`，只影响它的 `ServeHTTP`。摘流后的 POST 收到不可缓存的 503。PHP Hyperf 3.2.9 的默认 `jsonrpc-http` 客户端可能只报告 `RequestException`。按请求 ID 核对 HTTP 状态和业务实收，不能仅凭异常重放写入。
8. 对独立的 `multiplex.default` 监听器调用 `server.BeginDrain()`。所有连接上后续通过格式校验的调用默认收到 `-32002`，可用 `ProtocolErrors` 映射。心跳继续。重复调用返回同一通道，在所有已接纳调用的响应写完或放弃后关闭。它不保证对端已收到响应，处理器中不要等待自身完成。
9. 顺序 TCP 的 PHP 客户端用 `jsonrpc-tcp-length-check`，按手册配置四字节大端长度前缀。对 `*rpc.Server` 调用 `BeginTCPDrain()`，只影响该实例的 `ServeTCP`。每帧读完才决定是否接纳。空闲连接和半帧不阻塞完成信号，已接纳帧的写入完成或放弃后再关闭通道。

HTTP JSON-RPC 在等待响应头或读完响应时已超过总期限，客户端会放弃结果。按请求 ID 分别核对传输、对端实收和业务提交。写入结果未知时，按业务键查询后再决定能否安全重放。

HTTP JSON-RPC 发出请求前的本地错误不表示服务恢复，选址失败即使返回 `rpc.HTTPError(503)` 也不自动重试。区分调用方主动取消与传输中的超时，按 [hf-governance](hf-governance.md) 核对半开探测。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/rpc.Invoke`，核对请求与响应类型参数及幂等标记。需要节点反馈时另查 `go doc github.com/hyperf/hf/rpc.InvokeWithPool`，旧版随附框架可能没有此入口。

直接挂载 HTTP 时，保留一笔已接纳请求，触发摘流后确认新的 POST 返回 503 和 `Cache-Control: no-store`，业务次数不增加。验证原响应写完后完成通道关闭。未读完的上传和外层中间件不在等待范围内。

对接 PHP 时用 `rpc.NewMultiplexServer` 注册回显和失败路径，启动独立 TCP 监听器。让 Hyperf 的 `multiplex.default` 客户端并发发送带不同 `trace` 的成功和失败请求，逐帧检查通道、ID、异常数据及筛选后的上下文。PHP 端抛出异常前可能不会更新本地上下文，应核对解包结果。并发达到上限时新调用应返回 `-32000`，心跳仍有效。再让一笔慢请求保持在途，发起摘流。检查同一连接上的下一笔请求沿原通道和 ID 返回 `-32002`，业务无新增，慢请求仍能完成。验证顺序 TCP 时，用同一连接先成功调用一次，随后确认摘流拒绝的响应保留原 ID、请求关联信息和 `-32002`，业务只执行一次。业务方法也可能返回同码错误。写入结果不明时，先核实操作记录再决定是否重试。

## 场景一 · 类型契约

- 前置 本地生成的 billing 服务，确认请求结构和 `rpc billing` 参数。
- 操作 按 `hf help --app rpc billing` 发送合法样本，测试端点再返回错误 ID 和超过期限的响应。
- 预期 合法输入回显，错误编号可识别 `rpc.ErrProtocol`，超时退出，非幂等写不自动重试。
- 失败与清理 保存请求编号和错误种类，停掉本地监听。

## 场景二 · 多路复用双向互通

- 前置 在框架源码目录按手册准备独立的 PHP 运行环境。只使用回环地址和合成数据。
- 操作 运行 `make multiplex-interop`。分别用 PHP 客户端调 Go 和 Go 客户端调 PHP，同一连接上阻塞慢调用，等心跳与快调用先返回，再放行慢调用。
- 预期 两个方向均实际通过。响应通道、JSON 请求 ID 和上下文各自匹配，业务错误后还能发起新调用。PHP 服务端的未知路径返回 404，Go 默认返回 `-32601`。
- 失败与清理 按方向记录失败的路径、通道和错误码。确认连接与子进程已退出，禁止把跳过或手写回包计作真实服务端互通。

在框架根目录运行 `go test -race -count=1 -run "^TestPoolRetryRouting$" ./rpc`。权重 5∶1∶1、阈值 2、总次数 3，A 和 B 摘流时，核对仅避让上一次为 A → B → A，优先未尝试节点为 A → B → C。

## PHP 对照边界

- 部分迁移 · `hyperf/rpc`、`hyperf/rpc-client`、`hyperf/rpc-server`、`hyperf/json-rpc`、`hyperf/rpc-multiplex`、`hyperf/protocol`、`hyperf/socket`

主线手册 · [RPC 服务与客户端](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md)
