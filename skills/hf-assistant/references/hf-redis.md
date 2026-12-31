# Redis 客户端、会话与故障转移

接入 Redis、会话存储和故障切换？模型失效策略选 [hf-cache](hf-cache.md)。

Configure HF Redis sessions and test multi-Sentinel failover.

## 实施步骤

1. 单实例看地址、前缀、凭证来源与拨号、读写、等待超时，约束池上限。多 Sentinel 在应用中配置 go-redis 的 `redis.NewFailoverClient`，明确 MasterName、SentinelAddrs 与两套认证。连接与命令重试策略分别核实，写入结果不明先查账。
2. 先查 `go doc github.com/hyperf/hf/session`，随附版本可能无此包。`session.New` 共享调用方客户端，配置 Namespace、Name、正整秒 TTL。请求内 Load，发送响应前 Commit，登录切换轮换 ID。只在本地 HTTP 测试关闭安全 Cookie 要求。用 [hf-observability](hf-observability.md) 关联错误和连接指标。

计数先查 `go doc github.com/hyperf/hf/counter.NewShared`。随附运行时仅 Redis 相关预设包含该包。`counter.Local` 只在进程内累加，`counter.NewShared` 借用 Redis 客户端。写入结果不明时避免盲目重试。旧入口 `memory` 继续可用。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/session.Options`，确认 Cookie 名、命名空间和生存期限制。

## 场景一 · 会话过期

- 前置 隔离 Redis、短 TTL、测试 HTTP 请求和响应记录器。
- 操作 `manager.Load(r)` 后 Set 并 `s.Save(ctx, w)`，携带原 Cookie 在到期前后读取。
- 预期 到期前字段可见，到期后不能恢复原身份，Cookie 不含业务字段。
- 失败与清理 检查时间与作用域，销毁测试会话，关闭客户端，不输出 Cookie。

## 场景二 · 多节点切换

- 前置 获准的三 Sentinel、主从实例与专属前缀。
- 操作 使一个 Sentinel 不可达，隔离旧主并触发选主，以 `client.Ping(ctx)` 和新主上的独立读写核对恢复。
- 预期 在预算内失败或重连，报告实际超时、主节点身份、连接回收及数据缺口。不得据 Ping 推断零丢失。
- 失败与清理 停止探测，核对未决写，恢复拓扑和测试进程。

## PHP 对照边界

- 部分迁移 · `hyperf/redis`、`hyperf/session`

主线手册 · [缓存与租约](https://github.com/hyperf/hf-docs/blob/main/data/cache.md)
