# 订单批处理、金额与标识符

批量处理订单字段、时间和业务编号？存储分页选 [hf-database](hf-database.md)。

Transform HF collections and serialize decimal values, times and Snowflake IDs.

## 实施步骤

1. 先用 `stringable.Value(s).Trim().Upper()` 规范 SKU，`collection.Filter` 后按仓 `GroupBy`，再 `Chunk`。`KeyBy` 同键保留最后值，不能替代分组。用 `constants.New` 集中状态文案，用 `macro.Registry` 注册强类型扩展，同名注册会替换旧函数。旧版可继续用 `macroable.Registry`。
2. `rpn.Calculate("7 2 /", nil, 2)` 使用十进制。`carbon.New(t.UTC())` 截到微秒，JSON 编解码用 `github.com/hyperf/hf/codec/json` 的 `json.Encode` 和 `json.Decode[T]`。同一文件还用标准库 `encoding/json` 时，把 HF 包导入为 `hfjson`，调用 `hfjson.Decode[T]`。旧运行时仍可用 `serializer`。给 `snowflake.New(dc, worker)` 分配不冲突的节点号，调用 `Next(ctx)` 后保留字符串精度。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/snowflake.NewWithClock`，用独立可控时钟复现相同毫秒内的连续发号。

## 场景一 · 去重与分批

- 前置 准备 A、B、A 三行及空集合。
- 操作 用 `collection.GroupBy` 和 `collection.KeyBy` 对照，按大小 2 分块，修改浅拷贝中共享指针的值。
- 预期 分组保留两条 A，索引只剩最后一条，空输入不产任务。共享对象变化可见。
- 失败与清理 并发前复制可变字段，恢复测试数据，拒绝非正批大小。

## 场景二 · 金额和时间往返

- 前置 固定非 UTC 时区及含纳秒时间，隔离 ID 生成器。
- 操作 编码后解码订单，对比微秒、字符串 ID 和 `rpn.Calculate("9007199254740993.01 .02 +", nil, 2)`，另测超长数字和除零。
- 预期 金额为 9007199254740993.03，时刻按微秒一致，超限与除零返回错误。
- 失败与清理 保留合成失败样本，取消生成上下文，检查是否经 float64 丢失精度。

## PHP 对照边界

- 部分迁移 · `hyperf/collection`、`hyperf/stringable`、`hyperf/macroable`、`hyperf/codec`、`hyperf/serializer`、`hyperf/snowflake`、`hyperf/carbon`、`hyperf/constants`、`hyperf/rpn`
- Go 原生替代 · `hyperf/conditionable`、`hyperf/tappable`

主线手册 · [集合](https://github.com/hyperf/hf-docs/blob/main/core/collection.md)
