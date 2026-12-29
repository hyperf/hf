# 从 weave 迁移到编译期 AOP

[开发手册](../README.md) · [原有 Reader 示例](aop.md) · [编译期 AOP 手册](aop-examples.md)

以下步骤保留 `Reader.ReadThrough`、`Reader.ReadOne` 和 `catalog read` 命令。先确认本地、CI 和发布环境都能运行相同版本的 hf。需要多次调用 next 的重试逻辑应保留原方案。新方案的每一层只能委托一次。

## 固定公开行为

在原有示例项目中添加 `modules/catalog/reader_test.go`。测试通过公开入口调用，能发现内部调用绕过鉴权的问题。

~~~go
package catalog

import "testing"

func TestReadThrough(t *testing.T) {
	r := NewReader()
	if got, err := r.ReadThrough(t.Context(), "42"); got != "item:42" || err != nil {
		t.Fatalf("read: %q, %v", got, err)
	}
	if got, err := r.ReadThrough(t.Context(), "private"); got != "" || err == nil || err.Error() != "denied" {
		t.Fatalf("guard: %q, %v", got, err)
	}
}
~~~

~~~sh
hf generate .
go test -count=1 ./modules/catalog
go run . catalog read 42
~~~

确认返回 `item:42`。审计依次记录进入 ReadThrough、进入 ReadOne、退出 ReadOne、退出 ReadThrough。保存当前源码和生成文件，便于回退。

## 更换目标和切面

用下列代码替换 `modules/catalog/reader.go`。将两个私有实现改为公开方法，保留内部的 `r.ReadOne` 调用。审计通过 `p.Meta().Method` 获取方法名，优先级 100 使它包围优先级 10 的守卫。两个精确模式限定审计范围，以后新增的 Read 方法需要显式加入。守卫按参数名绑定 key，返回错误即可阻断调用。

~~~go
package catalog

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hyperf/hf/src/aop"
)

type Reader struct{}

func NewReader() *Reader { return &Reader{} }

func audit(ctx context.Context, p aop.Point) error {
	name := p.Meta().Method
	slog.InfoContext(ctx, "begin", "method", name)
	defer slog.InfoContext(ctx, "end", "method", name)
	return p.Proceed()
}

func guard(key string) error {
	if key == "private" {
		return errors.New("denied")
	}
	return nil
}

var _ = aop.Bind(aop.Match("Reader.ReadOne", "Reader.ReadThrough"), aop.Around(audit, 100))
var _ = aop.Require(aop.Bind((*Reader).ReadOne, aop.Before(guard, 10)))

func (r *Reader) ReadOne(_ context.Context, key string) (string, error) {
	return "item:" + key, nil
}

func (r *Reader) ReadThrough(ctx context.Context, key string) (string, error) {
	return r.ReadOne(ctx, key)
}

//hyperf:command catalog read
func Read(ctx context.Context, args []string, reader *Reader) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected one key")
	}
	return reader.ReadThrough(ctx, args[0])
}
~~~

如果原切面依赖实例状态，可在 Point 切面中通过 `aop.Receiver[*Reader](p)` 读取接收者，并检查第二个返回值。

本例已迁走包内全部 weave 目标。确认 `modules/catalog/zz_hyperf_weave.gen.go` 只含旧包装后，将它移出项目，否则生成器会报告 `no //hyperf:weave targets`。部分迁移时保留其他目标和对应规则，调整匹配范围并重新生成包装。避免为同一公开方法同时声明两套入口。

## 验证和发布

~~~sh
hf generate .
hf check .
hf aop explain ./modules/catalog Reader.ReadOne
hf go test -race -count=1 ./modules/catalog
hf go run . catalog read 42
hf build .
./dist/app catalog read 42
~~~

检查 explain 先列出 audit，再列出 guard。开发命令与发布产物都应返回 `item:42`，日志顺序与迁移前一致。单独执行 `./dist/app catalog read private` 应输出 `denied` 并以非零状态退出，拒绝路径也有两层审计。

将 CI 的测试入口改为 `hf go test ./...`。可单独运行 `go test -count=1 ./modules/catalog` 验证防漏保护。由于 guard 使用了 `aop.Require`，预期在包初始化时出现 `required binding was not woven`。没有该保护的绑定会被原生 Go 跳过。

回退时恢复旧源码和包装文件，撤销为该目标新增的绑定，执行 `hf generate .` 并重跑原测试。若项目还有其他编译期绑定，继续使用 hf 运行和发布。
