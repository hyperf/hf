# 面向切面编程

[开发手册](../README.md) · [依赖注入](di.md) · [调用上下文](context.md)

切面把审计、参数规范化等横跨多个方法的逻辑放到业务方法外层。HF 提供两种织入方式，可以按目标逐步采用。

| 需求 | 声明与构建方式 |
| --- | --- |
| 保留原生 Go 测试和构建流程，或需要多次调用下游 | 使用 `src/aspect` 和 `//hyperf:weave`。运行 `hf generate .` 生成公开方法，提交对应包装文件 |
| 直接增强已有函数或方法，按签名改参、读取注解或修改结果 | 使用 `src/aop`。通过 `hf go test`、`hf go run` 和 `hf build` 织入，每层最多委托一次 |

两个示例可以独立运行。

- 生成公开方法时，从[为一组方法添加审计](#为一组方法添加审计)开始。
- 保留已有方法时，直接看[编译期切面示例](#为已有方法添加编译期切面)、[调整切面行为](#调整编译期切面的行为)或[生成与排查](#生成预览与排查)。

## 为一组方法添加审计

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/catalog/reader.go`。下面的 `ReadThrough` 调用同一实例的 `ReadOne`。两个入口都记录审计信息，只有 `ReadOne` 检查能否读取指定记录。

~~~go
package catalog

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hyperf/hf/src/aspect"
)

type Reader struct{}
type read = aspect.Method[string, string]

func NewReader() *Reader { return &Reader{} }

//hyperf:weave rule 100 Read* ReadOne
func (r *Reader) audit(name string, next read) read {
	return func(ctx context.Context, key string) (string, error) {
		slog.InfoContext(ctx, "begin", "method", name)
		defer slog.InfoContext(ctx, "end", "method", name)
		return next(ctx, key)
	}
}

//hyperf:weave rule 10 ReadOne
func (r *Reader) guard(_ string, next read) read {
	return func(ctx context.Context, key string) (string, error) {
		if key == "private" {
			return "", errors.New("denied")
		}
		return next(ctx, key)
	}
}

//hyperf:weave ReadOne rules
func (r *Reader) readOne(_ context.Context, key string) (string, error) {
	return "item:" + key, nil
}

//hyperf:weave ReadThrough rules
func (r *Reader) readThrough(ctx context.Context, key string) (string, error) {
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

在应用根目录 `demo/` 运行。

~~~sh
hf generate .
hf check .
hf describe aspects
go run . catalog read 42
go run . catalog read private
~~~

第一条业务命令输出 `item:42`。日志依次显示进入 `ReadThrough`、进入 `ReadOne`、退出 `ReadOne`、退出 `ReadThrough`。第二条命令报错 `denied` 并以非零状态退出。守卫没有调用 `next`，因此跳过了读取逻辑，两层审计的 `defer` 仍会执行。示例中的字符串检查仅用于演示短路。

`hf describe aspects` 会列出 `ReadOne`、`ReadThrough` 以及两条规则的声明和源码位置。要确认某个方法实际执行的切面及顺序，请检查生成的 `modules/catalog/zz_hyperf_weave.gen.go`。只需单方法示例时，可用 [`hf make aspect note`](../quick-start/generators.md) 生成一个带输入规范化逻辑的服务。

## 选择方法

在私有切面方法上使用 `//hyperf:weave rule 优先级 模式 [更多模式]`，在私有业务方法上使用 `//hyperf:weave 公开方法名 rules`。

- 匹配目标为同一接收者上显式选择 `rules` 的公开方法名，区分大小写。`*` 可以匹配零个或多个字符。`Read*` 和 `ReadOne` 同时命中时，同一条规则只执行一次。
- 优先级数值大的在外层。同优先级按包内文件名的字典序、文件内声明顺序进入。外层最先进入、最后返回。
- `Reader` 和 `*Reader` 分别匹配。业务方法接收者须为非泛型类型，方法签名为 `(context.Context, In) (Out, error)`。多个参数或结果可以组合成结构体。切面的 `aspect.Method[In, Out]` 必须和目标方法匹配。
- 规则不会自动应用到没有标记的方法或其他接收者。如果某条规则没有匹配任何入口，或选择了 `rules` 的入口没有匹配规则，生成器会报告源文件位置。

## 在内部调用时保留切面

生成器在 `modules/catalog/zz_hyperf_weave.gen.go` 里写入 `ReadOne` 和 `ReadThrough`。业务代码也要调用生成的公开方法。若将示例中的 `r.ReadOne(ctx, key)` 改为 `r.readOne(ctx, key)`，生成器会报告 `bypasses advice, use ReadOne`。该检查只覆盖本次构建选中的包源码。权限敏感的操作仍应校验真实调用者和资源归属。

共享接收者上的切面可以访问[构造时注入的服务](di.md)。每次调用的计时、跟踪信息请保存在返回函数的局部变量或 `ctx` 里。跨请求共享的可变字段需要自行同步。

## 显式声明一条调用链

若各业务方法使用的切面差别很大，也可以直接列出切面。要将上例改成显式链，移除 `audit` 和 `guard` 上两条 `rule` 声明，保留两个方法体，再分别将业务方法的声明替换为下表中的内容。

| 业务方法 | 替换声明 |
| --- | --- |
| `readOne` | `//hyperf:weave ReadOne once self.guard:10 self.audit:100` |
| `readThrough` | `//hyperf:weave ReadThrough once self.audit:100` |

`self.` 引用当前接收者的方法或已初始化的函数字段。包级切面直接写名称。显式链同优先级时按列出顺序进入。替换后重新执行 `hf generate .`，两个命令的业务行为保持一致。

## 控制委托次数

使用 `rules` 或显式链上的 `once` 时，每次调用都重新建立切面链，每一层最多委托一次。第二次调用 `next` 会得到输出类型的零值和 `aspect.ErrNextCalled`，即使第一次调用失败或触发 panic 也不会恢复次数。不要保存 `next` 留给下一次请求。

省略显式链的 `once` 时允许多次委托，应先确认业务操作可安全重复。需要手动装配时，可选用 `aspect.Bind` 绑定固定顺序的切面，或用 `aspect.BindRules` 在装配时为一个方法匹配规则。调用方须通过返回的函数进入切面链，直接调用原函数会跳过切面。

## 为已有方法添加编译期切面

假设已有一个 `Reader.Read` 方法。调用方传入 `" 42 "` 时，希望读取 `42`。传入 `" private "` 时，希望拒绝访问，同时记下这次失败。下面用三个切面实现，业务方法仍然只负责读取。

在支持 `hf go` 的 HF 版本中，用 `hf new --preset minimal demo example.org/demo` 创建应用，进入 `demo/`。已有应用可直接从新建文件开始。如果应用里已有上面的 `catalog` 示例，请改用 `hf go run . catalog read 42` 运行旧命令。两个命令共享应用入口，启动时都会初始化下文受 `aop.Require` 保护的包。

### 声明目标和切面

新建 `modules/files/reader.go`。这里用拼接字符串模拟读取，用固定键演示拒绝访问。实际授权应根据调用者身份和资源归属判断。

~~~go
package files

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/hyperf/hf/src/aop"
)

type Reader struct{}

func NewReader() *Reader { return &Reader{} }

func (*Reader) Read(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "file:" + key, nil
}

func trim(key *string) { *key = strings.TrimSpace(*key) }

var ErrDenied = errors.New("denied")

func guard(key string) error {
	if key == "" || key == "private" {
		return ErrDenied
	}
	return nil
}

func audit(ctx context.Context, p aop.Point, event string) error {
	err := p.Proceed()
	slog.InfoContext(ctx, event, "method", p.Meta().Method, "err", err)
	return err
}

var _ = aop.BindWithContext((*Reader).Read,
	aop.Around(audit, 100).With("event", "file.read"),
)

var _ = aop.Require(aop.Bind((*Reader).Read,
	aop.Before(trim, 80),
	aop.Before(guard, 60),
))

//hyperf:command files read
func ReadFile(ctx context.Context, args []string, reader *Reader) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected one key")
	}
	return reader.Read(ctx, args[0])
}
~~~

`aop.Bind` 放在目标所在包的顶层，使用 `var _ = ...` 声明。方法写成方法表达式 `(*Reader).Read`，不要传入已绑定实例的 `reader.Read`。包级函数直接传函数名。切面可以是本包函数或从其他包导入的导出函数。

普通 `Bind` 允许目标省略上下文或末尾的 `error`，具体要求取决于各个切面的签名。`BindWithContext` 要求所有命中目标的首参都是 `context.Context`。

同一目标的多个绑定按优先级从大到小进入，默认优先级为 0。同优先级按编译输入中的声明顺序进入。返回时按相反顺序退出。这里把审计放在最外层，确保守卫拒绝访问时也能记录错误。

| 优先级 | 切面 | 执行过程 |
| --- | --- | --- |
| 100 | `audit` | `p.Proceed()` 调用内层，返回后记录方法名和错误。用 `return err` 将拒绝原因交给调用者 |
| 80 | `trim` | 按业务参数名 `key` 绑定。`*string` 让切面可以改写本次调用的参数，后续各层看到清理后的值 |
| 60 | `guard` | 返回 `error` 的 `Before` 就是守卫。返回 `nil` 才会进入业务方法，返回错误时业务结果为零值 |

`aop.Require` 保护它包住的绑定。普通 `go build` 可能编译成功，但未织入的程序在初始化这个包时会 panic。没有保护的绑定则会被原生 Go 跳过。请同时调整本地、IDE、CI 和发布流程的入口。

### 运行并核对执行顺序

在应用根目录执行。这里的 `hf generate .` 为新命令和构造函数生成装配。编译期切面在 `hf go` 或 `hf build` 编译时织入，默认只修改临时编译输入。

~~~sh
hf generate .
hf check .
hf aop explain ./modules/files Reader.Read
hf go run . files read " 42 "
~~~

`explain` 应依次列出 `100 point audit`、`80 before trim` 和 `60 guard guard`，还能看到参数来源、切面定义和绑定位置。第一条业务命令返回 `file:42`，审计日志含 `file.read method=Read err=<nil>`。

再单独运行拒绝用例。保留引号中的空格，才能验证守卫收到的是清理后的键。

~~~sh
hf go run . files read " private "
~~~

命令输出 `denied` 并以非零状态退出。日志含 `file.read method=Read err=denied`。如果把守卫放到 `trim` 之前，带空格的键会绕过本例的检查。

### 用测试固定成功和拒绝行为

新建 `modules/files/reader_test.go`。直接调用公开方法即可覆盖整个切面链。

~~~go
package files

import (
	"errors"
	"testing"
)

func TestRead(t *testing.T) {
	r := NewReader()
	got, err := r.Read(t.Context(), " 42 ")
	if got != "file:42" || err != nil {
		t.Fatalf("read: got %q, %v", got, err)
	}
	got, err = r.Read(t.Context(), " private ")
	if got != "" || !errors.Is(err, ErrDenied) {
		t.Fatalf("guard: got %q, %v", got, err)
	}
}
~~~

~~~sh
hf go test -race -count=1 ./modules/files
hf build .
./dist/app files read " 42 "
~~~

测试应通过，发布产物也应返回 `file:42`。需要验证防漏保护时，单独执行 `go test -count=1 ./modules/files`，预期出现 `required binding was not woven`。

## 调整编译期切面的行为

以下写法分别从上面的 `modules/files/reader.go` 出发。每次改完可用 `hf aop explain ./modules/files Reader.Read` 查看实际绑定，再运行 `hf go test ./modules/files`。

### 就近标注单个方法

只想在方法旁标注审计时，删除原先包含 `audit` 的整段 `var _ = aop.BindWithContext(...)`，保留 `audit` 函数和受 `Require` 保护的绑定。在 `Read` 的声明正上方添加一行。

~~~go
//hyperf:aspect audit priority=100 event="file.read"
~~~

`//hyperf:aspect` 对应环绕切面，`//hyperf:before` 对应前置切面或守卫。例如 `//hyperf:before trim priority=80` 与 `aop.Before(trim, 80)` 的作用相同。对同一个切面只选一种写法，避免重复执行。指令可以和 `//hyperf:route`、`//hyperf:command`、`//hyperf:provide` 一起标在目标上。选项支持常量字面量，需要动态值或防漏保护时使用 Go 声明。

### 按需生成切面参数

`.With("event", "file.read")` 按切面形参名传入常量。若多个方法共用审计，可将 `audit` 函数和它的绑定替换为下面的代码，根据目标名称生成事件名。

~~~go
func eventName(m aop.Meta) string { return "file." + m.Method }

func audit(ctx context.Context, p aop.Point, event aop.Lazy[string]) error {
	err := p.Proceed()
	slog.InfoContext(ctx, event.Get(), "method", p.Meta().Method, "err", err)
	return err
}

var _ = aop.BindWithContext((*Reader).Read,
	aop.Around(audit, 100).WithMetaFunc("event", eventName),
)
~~~

此时日志中的事件名变为 `file.Read`。不需要目标信息时可以用 `.WithFunc("event", fn)`，其中 `fn` 的签名为 `func() string`。形参写成 `string` 会在进入切面时求值，写成 `aop.Lazy[string]` 则在每次 `Get()` 时调用提供者。要复用同一次求值的结果，请保存在局部变量中。选项名不能与目标业务参数名冲突。

### 用强类型 next 给下游设置超时

当切面知道目标的返回类型时，可直接接收 `next`。在导入列表中加入 `"time"`，将以下代码追加到文件末尾。守卫通过后才开始计时。

~~~go
func limit(ctx context.Context, next func(context.Context) (string, error)) (string, error) {
	child, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return next(child)
}

var _ = aop.Bind((*Reader).Read, aop.Around(limit, 40))
~~~

`next(child)` 把派生的上下文传给业务方法，下游仍需主动响应取消。无需替换上下文时，可以把 `next` 声明为 `func() (string, error)` 并调用 `next()`。业务参数已经绑定，无需再传 `key`。每层最多委托一次。重复调用带末尾 `error` 的强类型 `next` 会返回 `aop.ErrNextCalled`，无末尾 `error` 时会 panic。

### 用 Point 读取参数并提前返回

需要在多种签名间复用逻辑时，可以通过 `aop.Point` 访问本次调用。切面可以在 `Point` 之前接收 `context.Context`，也可以选择返回 `error`。无返回值的切面默认保留下游错误。有错误返回值的切面要透传下游错误时，应像 `audit` 一样返回 `Proceed` 的执行结果。

将以下代码追加到文件末尾，用固定键模拟缓存命中。缓存切面的优先级低于守卫，让缓存命中也经过权限检查。

~~~go
func sample(p aop.Point) error {
	key, ok := aop.Arg[string](p, "key")
	if !ok {
		return aop.ErrBinding
	}
	if key == "sample" {
		return aop.Return(p, "cached:sample", nil)
	}
	return p.Proceed()
}

var _ = aop.Bind((*Reader).Read, aop.Around(sample, 40))
~~~

运行 `hf go run . files read " sample "` 应得到 `cached:sample`。命中时 `aop.Return` 写入业务值和错误，外层的 Go `return` 结束切面。未命中时 `p.Proceed()` 继续调用业务方法。

| 需要做什么 | 写法与约束 |
| --- | --- |
| 读取目标信息和接收者 | `p.Meta().Method` 获取方法名。`r, ok := aop.Receiver[*Reader](p)` 获取当前实例，使用前检查 `ok` |
| 改写参数 | 在委托前调用 `aop.SetArg(p, "key", value)` 并检查错误。开始委托后会返回 `aop.ErrStarted` |
| 替换上下文 | 目标首参是 `context.Context` 时可调用 `p.ProceedContext(child)`。它与 `p.Proceed()` 共用一次委托机会，重复调用返回 `aop.ErrNextCalled` |
| 修改成功结果 | 委托成功后用 `v, ok := aop.Value[string](p)` 读取唯一业务值，再用 `aop.SetValue(p, v)` 写回。多值用 `aop.Result[T](p, index)` 和 `aop.SetResult(p, index, v)`，从 0 开始，末尾的 `error` 不占序号 |
| 处理错误 | `aop.Error(p)` 读取当前错误。委托后可用 `aop.SetError(p, err)` 覆盖或 `aop.ClearError(p)` 清除。切面显式返回的非空错误优先。成功返回前必须写齐业务结果，否则会得到 `aop.ErrMissingResult` |

参数名和结果下标须是编译期常量，读写类型须与目标签名匹配。只在当前切面内同步操作 `p`，不要保存它、传给辅助函数或交给 goroutine。需要异步处理时先取出所需数据。

### 批量匹配、排除目标和覆盖注解

如果多个读取入口需要不同的审计事件，可以用 Go 类型描述配置。删除原示例的 `audit` 函数和它的 `BindWithContext` 声明，保留清理和守卫的绑定，再追加以下代码。

~~~go
func (r *Reader) ReadLatest(ctx context.Context) (string, error) {
	return r.Read(ctx, "42")
}

func (*Reader) ReadHealth() bool { return true }

type Audit struct{ Event string }

func record(ctx context.Context, p aop.Point, cfg Audit) error {
	err := p.Proceed()
	slog.InfoContext(ctx, cfg.Event, "method", p.Meta().Method, "err", err)
	return err
}

var policy = aop.Annotate[Audit](aop.Around(record, 100))

var _ = aop.BindWithContext(
	aop.Match("Reader.Read*").Exclude("Reader.ReadHealth"),
	policy.With(Audit{Event: "file.lookup"}),
)

var _ = aop.Bind((*Reader).Read, policy.With(Audit{Event: "file.read"}))
~~~

运行以下命令检查匹配结果。

~~~sh
hf aop usages ./modules/files Audit
hf aop explain ./modules/files Reader.Read
hf aop explain ./modules/files Reader.ReadLatest
~~~

- `Read` 的显式 `Audit` 覆盖批量默认值，事件为 `file.read`，同一次调用只执行一次 `record`。同一级别重复绑定同类型注解会报错。
- `ReadLatest` 使用默认事件 `file.lookup`。它内部又调用 `Read`，因此先看到内层的 `file.read`，再看到外层的 `file.lookup`。
- `ReadHealth` 在检查签名前已被排除，无需接受上下文。`Exclude` 只影响当前 `Match`，其他独立绑定仍然有效。

`Match` 只搜索当前包。`Reader.Read*` 匹配方法，`Read*` 只匹配包级函数。每个模式都必须命中，每个排除模式都必须匹配原集合中的目标，最终至少保留一个目标。如果只想附加元数据，可在绑定中加入 `aop.Tag(...)`，由已有切面用 `aop.Annotation[T](p)` 读取。标签本身不会增加切面。

## 生成、预览与排查

以下命令在应用根目录运行，目标选择器写作 `Reader.Read`，省略 Go 方法表达式里的括号和星号。

~~~sh
hf aop usages ./modules/files guard
hf aop preview ./modules/files Reader.Read
hf aop gen --dry-run --kind around --name Trace ./modules/files Reader.Read
~~~

`usages` 反查守卫绑定到哪些目标，`preview` 显示生成的入口和抽出的业务函数体。`gen` 根据目标签名生成切面模板，可选 `before`、`guard`、`around`、`point`。去掉 `--dry-run` 后会创建 `modules/files/aop_Trace_hook.go`，其中包含切面函数和绑定，遇到同名符号或现有文件会报错。

如需在源码中保留可阅读的织入预览，可按需执行下面的命令。快照只是注释，不能让原生 Go 构建执行切面。

~~~sh
hf aop sync ./modules/files
hf aop sync --check ./modules/files
hf aop clean ./modules/files
~~~

`sync` 写入快照，`sync --check` 只检查是否过期，`clean` 移除快照。省略包路径时三者默认选择 `./...`。

| 现象 | 检查方法 |
| --- | --- |
| `hf describe aspects` 看不到目标 | 该命令列出 `weave` 声明。编译期绑定用 `hf aop explain` 查询 |
| 业务结果没有变化或出现 `required binding was not woven` | 核对实际运行的测试和构建命令。使用 `hf go test`、`hf go run`、`hf go build` 或 `hf build` |
| 改名后无法编译 | 核对 `Match` 模式、切面形参名和 `Arg` 的常量名。守卫和返回 `error` 的 Point 切面要求目标以 `error` 结尾 |
| 批量绑定出现签名错误 | 检查命中集合，缩小模式或排除不兼容的目标。泛型函数、泛型接收者方法、变参函数、`init` 和直接调用 `recover` 的目标不支持织入 |

更多签名组合、跨包复用和生成代码示例见[编译期 AOP 完整示例与 API 手册](aop-examples.md)。已有 `//hyperf:weave` 项目可按[迁移指南](aop-migration.md)逐个切换目标。
