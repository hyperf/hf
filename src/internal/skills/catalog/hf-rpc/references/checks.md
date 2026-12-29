# 类型化 JSON-RPC 与传输边界的验证

在目标版本运行 `go doc github.com/hyperf/hf/src/rpc.Invoke`，核对请求与响应类型参数及幂等标记。

## 场景一 · 类型契约

- 前置 本地生成的 billing 服务，确认请求结构和 `rpc billing` 参数。
- 操作 按 `hf help --app rpc billing` 发送合法样本，测试端点再返回错误 ID 和超过期限的响应。
- 预期 合法输入回显，错误编号可识别 `rpc.ErrProtocol`，超时退出，非幂等写不自动重试。
- 失败与清理 保存请求编号和错误种类，停掉本地监听。

## 场景二 · 复用乱序

- 前置 用 net.Pipe 和支持编号的帧测试端。
- 操作 并发两个 `mux.Call`，用 `protocol.WritePacket` 倒序回包，再对 `mux.Ping` 回 pong 或异常帧。
- 预期 每个调用取得各自数据，异常心跳或断帧不会被当成成功响应。
- 失败与清理 为每次调用设期限，关闭两端并等待读写协程退出。

## PHP 对照边界

- 部分迁移 · `hyperf/rpc`、`hyperf/rpc-client`、`hyperf/rpc-server`、`hyperf/json-rpc`、`hyperf/rpc-multiplex`、`hyperf/protocol`、`hyperf/socket`
