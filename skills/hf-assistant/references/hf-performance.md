# 拆分恢复窗口的尾延迟

定位恢复后的 p99 回退？启用追踪或指标选 [hf-observability](hf-observability.md)。

Attribute HF p99 regressions across locks, MySQL commits and Redis recovery.

## 实施步骤

1. 固定二进制、池、存储、持久化、数据形态和请求到达率，交错跑基线与候选。分别定义启动、稳定、故障、恢复窗口，记录 CPU、RSS、成功、错误、超时和缺样。`counter.Local` 是进程内计数器，`counter.NewShared` 走 Redis，会引入额外依赖成本。
2. 按操作 ID 留单调时长和阶段起止，拆开分区锁、`db.Stats()` 等待增量、事务提交、Redis 池等待及实际调用。不要相加各阶段 p99。保留脱敏逐笔样本、样本分母和计算式，恢复相关性需单变量对照验证。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/database.PoolOptions`，确认测试组的空闲与打开连接上限均有记录。

## 场景一 · 复算 p99

- 前置 两个相同资源的隔离服务，预先定义窗口、时间单位与失败口径。
- 操作 对每窗成功耗时升序取 `ceil(0.99*n)` 位，列 n、总数、超时和最大值。重复试验单独出表。
- 预期 原始样本可复算，空窗标无数据，冷启动与恢复不混算，不平均分位数。
- 失败与清理 检查丢样、时钟跳变和负载器饱和，停止负载并保留脱敏记录。

## 场景二 · 区分测量成本

- 前置 相同存储与 Redis 故障脚本，明细开关可控。
- 操作 先交错关闭与开启观测，再固定观测只改变一个池参数，关联 `WaitDuration`、提交时长和慢 Redis 调用覆盖率。
- 预期 报告每个对照的差值、共同慢样本数和分母。覆盖不足不归因，连接与恢复细查 [hf-redis](hf-redis.md)。
- 失败与清理 撤除故障，核对未决操作，恢复池、观测和隔离存储设置。

## PHP 对照边界

- 部分迁移 · `hyperf/memory`

主线手册 · [单服务支持范围](https://github.com/hyperf/hf-docs/blob/main/core/support.md)
