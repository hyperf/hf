# 集合

[开发者手册](../README.md) · [数据校验](validation.md) · [调用上下文与并行任务](context.md)

`collection` 包提供处理 Go 切片的泛型函数。可以直接把查询结果传给这些函数，得到普通切片、分组列表或按键索引的映射。各函数会立即计算结果，无需构造集合对象。

## 按仓库整理发货明细

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/shipping/entry.go`。示例过滤零数量明细，按仓库分组，再把有效明细拆成指定大小的批次。

~~~go
package shipping

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hyperf/hf/src/collection"
)

type Line struct {
	Warehouse string
	SKU       string
	Quantity  int
}

//hyperf:command shipping plan
func Plan(_ context.Context, args []string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected batch size")
	}
	size, err := strconv.Atoi(args[0])
	if err != nil || size < 1 {
		return "", errors.New("expected a positive batch size")
	}

	lines := []Line{
		{"west", "A", 2},
		{"east", "B", 3},
		{"west", "X", 0},
		{"west", "C", 1},
		{"east", "A", 5},
	}
	active := collection.Filter(lines, func(l Line) bool { return l.Quantity > 0 })
	warehouses := collection.GroupBy(active, func(l Line) string { return l.Warehouse })
	sku := func(l Line) string { return l.SKU }

	var summary []string
	for _, group := range warehouses {
		names := collection.Map(group.Items, sku)
		summary = append(summary, group.Key+"="+strings.Join(names, ","))
	}

	batches := collection.Chunk(active, size)
	latest := collection.KeyBy(active, sku)
	return fmt.Sprintf("%s batches=%d last-A=%d",
		strings.Join(summary, " "), len(batches), latest["A"].Quantity), nil
}
~~~

在应用根目录 `demo/` 运行。

~~~sh
hf generate .
hf check .
go run . shipping plan 3
~~~

输出 `west=A,C east=B,A batches=2 last-A=5`。数量为零的 `X` 被过滤，剩下四条按原始顺序分成三条和一条两个批次。`A` 有两条明细，按仓库分组时两条都保留，按商品编号建立索引时只保留最后一条。

如需保证每个批次只属于一个仓库，在遍历 `warehouses` 时分别调用 `collection.Chunk(group.Items, size)`。拆分批次只改变数据组织方式，任务并发上限和取消策略可以通过 [`invocation.Parallel`](context.md) 单独设置。

## 选择操作

| 函数 | 返回类型 | 顺序与重复键 |
| --- | --- | --- |
| `Map(items, fn)` | `[]U` | 每个元素转换一次，顺序和长度保持不变，允许改变元素类型 |
| `Filter(items, keep)` | `[]T` | 保留符合条件的元素，维持原顺序，下标从零连续排列 |
| `GroupBy(items, key)` | `[]collection.Group[K, T]` | 分组按键首次出现的顺序排列，组内保留原顺序，使用 `Key` 和 `Items` 读取 |
| `KeyBy(items, key)` | `map[K]T` | 同一键最后出现的元素覆盖前面的元素，遍历顺序不保证 |
| `Chunk(items, size)` | `[][]T` | 每批最多 `size` 个元素，最后一批可以更短 |

需要列出同一商品的全部明细时，按 `SKU` 做 `GroupBy`。需要计算总量时，再遍历每组的 `Items` 累加。`KeyBy` 不会对重复项求和或报告冲突。查询可能不存在的商品时，用 `line, ok := latest[id]` 区分缺失和元素零值。

## 空输入、键类型和错误

- 输入为 `nil` 或空切片时，列表操作返回非 `nil` 的空切片，`KeyBy` 返回空映射。对结果做 JSON 编码，分别得到 `[]` 和 `{}`。
- `Chunk` 的 `size` 小于或等于零时返回空切片。示例先检查命令参数，因此 `go run . shipping plan 0` 会报告 `expected a positive batch size`，避免用户误认为没有数据。
- `GroupBy` 和 `KeyBy` 使用 Go 的映射键相等规则，不会转换数字字符串和布尔值。键类型必须可比较。若使用 `any` 作为键，确保动态值也可比较。以切片或映射作为动态键会触发 panic。
- 回调没有错误返回通道。数据转换有可能失败时，可以先做[数据校验](validation.md)，或用显式循环逐项处理错误。不要在回调中修改输入。

## 结果是否共享内存

操作会创建新的结果容器。每个分块也有独立的底层切片，给分块元素重新赋值不会覆盖原切片。但元素本身按 Go 赋值规则浅拷贝，元素内的指针、映射和子切片仍可能引用相同数据。并发修改这些数据前，应明确所有权或提供同步保护。

这些操作都需要输入切片已经在内存中。处理大表时，应先在数据源端分页或分批读取，再对每批结果操作。一次加载全部记录再调用 `Chunk`，仍需为整份输入和分块结果占用内存。
