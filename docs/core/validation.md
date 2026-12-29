# 数据校验

[开发者手册](../README.md) · [HTTP 请求与绑定](../web/request.md) · [集合](collection.md)

`validation.Validate` 可以直接检查命令参数、队列消息或已经解码的对象，无需启动 HTTP 服务。只有输入符合规则时才继续业务操作。需要先检查调用权限时，可以使用 `validation.FormRequest[T]`。

## 校验一组订单明细

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/orders/check.go`。每笔明细必须有商品编号、正整数数量和配送方式。只有选择配送的明细才要求地址。

~~~go
package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/hyperf/hf/src/validation"
)

func positive(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	n, err := number.Int64()
	return err == nil && n > 0
}

var fields = []validation.Field{
	{Path: "lines", Rules: []validation.Rule{
		validation.Required(), validation.Array(), validation.Length(1, 50),
	}},
	{Path: "lines.*.sku", Rules: []validation.Rule{
		validation.Required(), validation.Match(regexp.MustCompile(`^[A-Z][0-9]+$`)),
	}},
	{Path: "lines.*.qty", Bail: true, Rules: []validation.Rule{
		validation.Required(), validation.Integer(), validation.Custom("positive", positive),
	}},
	{Path: "lines.*.delivery", Rules: []validation.Rule{
		validation.Required(), validation.Match(regexp.MustCompile(`^(ship|pickup)$`)),
	}},
	{Path: "lines.*.address", Rules: []validation.Rule{
		validation.RequiredIf("lines.*.delivery", "ship"), validation.String(),
	}},
}

//hyperf:command orders check
func Check(_ context.Context, args []string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected one JSON object")
	}
	d := json.NewDecoder(strings.NewReader(args[0]))
	d.UseNumber()
	var input map[string]any
	if err := d.Decode(&input); err != nil || input == nil || d.Decode(new(any)) != io.EOF {
		return "", validation.ErrInput
	}

	err := validation.Validate(input, fields...)
	var failed *validation.Errors
	if errors.As(err, &failed) {
		var problems []string
		for _, path := range failed.Order {
			problems = append(problems, path+"="+strings.Join(failed.Fields[path], ","))
		}
		return "", fmt.Errorf("invalid order: %s", strings.Join(problems, " "))
	}
	if err != nil {
		return "", err
	}
	return "ok", nil
}
~~~

在应用根目录 `demo/` 运行。

~~~sh
hf generate .
hf check .
go run . orders check '{"lines":[{"sku":"A7","qty":2,"delivery":"pickup"}]}'
go run . orders check '{"lines":[{"sku":"B2","qty":0,"delivery":"ship"}]}'
~~~

第一条业务命令输出 `ok`。第二条命令报错 `invalid order: lines.0.qty=positive lines.0.address=required_if` 并以非零状态退出。将数量改成字符串 `"2"` 会得到 `integer` 错误，因为字符串和整数的类型不同。

## 选择字段和路径

- 校验器按输入对象的 JSON 表示读取字段。结构体遵循 `json` 标签，`omitempty` 可能省略值为零的字段。若要区分客户端没有发送某字段和显式发送零值，使用保留键存在信息的映射。
- 用 `.` 分隔对象路径。数组索引从零开始，`lines.0.sku` 表示第一笔明细，`lines.*.sku` 遍历所有实际存在的元素。顶层必须是对象，路径不能以 `*` 开头。子项规则不会让缺失或空数组自动报错，父路径要单独声明 `Required()` 和 `Array()`。
- 关联字段路径从根对象开始解析。`lines.*.address` 引用 `lines.*.delivery` 时，两处星号对应同一笔明细。关联路径中的星号数量不能超过目标路径中的数量。
- `Validate` 只检查列出的规则，不会清洗数据、删除未知键或把字符串转成数字。处理外部输入时应在解码或绑定处另外限制大小及允许的字段，参见[请求绑定](../web/request.md)。

## 缺失、空值和类型

| 规则 | 含义 |
| --- | --- |
| `Required()` | 字段存在且有内容。`null`、纯空白字符串、空数组和空对象均不通过。`false` 和 `0` 通过 |
| `Present()` | 必须有这个键，允许值为 `null` |
| `Missing()` | 禁止该键，包括显式的 `null` 和零值 |
| `Filled()` | 可以省略，提供后必须有内容 |
| `String()`、`Boolean()`、`Array()` | 分别检查 JSON 字符串、布尔值和数组 |
| `Integer()` | JSON 数字必须能按十进制整数解析到 `int64` |
| `Length(min, max)` | 范围包含两端，按字符串的 Unicode 码点数或数组元素数计算 |
| `Match(pattern)` | 使用 Go 正则表达式。需要整串匹配时用 `^` 和 `$` 限定范围 |

缺失字段只执行存在性和条件必填规则。`Nullable: true` 让显式的 `null` 也跳过普通类型与内容检查，但不会跳过 `Required()` 等存在性规则。存在性检查失败后会停止该字段当前规则组的后续检查。若希望其他检查也遇错即停，可设置 `Bail: true`。

## 关联字段与自定义规则

| 规则 | 何时生效 |
| --- | --- |
| `RequiredIf(path, values...)`、`RequiredUnless(path, values...)` | 对方字段匹配任一给定标量时必填，或除匹配时外均必填。缺失和显式 `null` 有区别 |
| `RequiredWith(paths...)`、`RequiredWithAll(paths...)` | 任一或全部关联字段有内容时必填 |
| `RequiredWithout(paths...)`、`RequiredWithoutAll(paths...)` | 任一或全部关联字段缺失或为空时必填 |
| `Same(path)`、`Different(paths...)` | 要求关联字段存在，且当前值与其相等或与每一个值都不同 |
| `Confirmed()` | 需要与同路径加 `_confirmation` 的字段相等 |

关联比较检查 JSON 类型和值。`Same`、`Different` 和 `Confirmed` 属于普通规则，若目标字段必须存在，请同时加上 `Required`。

自定义规则用 `validation.Custom(code, check)`。错误码应是固定的公开标识符，以英文字母开头，后续可用字母、数字、下划线和连字符。回调接收规范化的 JSON 值，数字是 `json.Number`。回调应只读，不要把用户输入拼接进错误码。

## 处理错误和授权

- `errors.As` 可以取得 `*validation.Errors`。`Order` 保留字段首次出错的顺序，`Fields` 按路径保存去重后的错误码。向用户展示时可以按错误码映射到本地化消息。
- `errors.Is(err, validation.ErrRules)` 表示规则声明有误，例如空规则组、长度范围颠倒或无效关联路径。`validation.ErrInput` 表示无法编码成 JSON 对象。应分别处理配置问题和输入问题。
- 需要授权时，创建 `validation.FormRequest[T]`，传入 `Fields` 和 `Authorize func(context.Context) (bool, error)`，再调用 `form.Validate(ctx, input)`。授权检查先于字段校验。省略授权函数或返回拒绝会得到 `validation.ErrUnauthorized`，授权函数自己的错误原样返回。仅在明确公开的场景使用 `validation.Allow`。
