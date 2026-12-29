# 编译期 AOP 完整示例与 API 手册（`src/aop`）

[开发手册](../README.md) · [面向切面编程](aop.md) · [hf 命令行](../quick-start/cli.md)

使用 `hf go` 或 `hf build` 时，编译代理在临时编译输入中提取业务函数体并生成同名入口。默认保留项目源码。显式执行 `hf aop gen`、同步或清理注释快照会修改工作区。切换已有项目请先看[迁移指南](aop-migration.md)。

各节业务示例可放在独立目录中，使用 `hf go test ./...` 编译。第 3 节两种写法任选一种。第 4 至 7 节的织入结果来自 `hf aop preview`，仅供阅读。入口与函数体可能来自不同文件，依赖原文件的导入和声明，生成的标识符也可能变化。

---

## 目录

常用操作包括[防漏织入](#33-要求指定绑定必须织入)、[单值和错误控制](#64-point-单值和错误控制)、[排除目标](#83-排除批量匹配的目标)、[类型注解](#93-用-go-类型声明注解)、[生成切面](#115-从业务签名生成切面)和[同步快照](#116-同步可读的织入快照)。

1. [Hyperf（PHP）与 HF（Go `src/aop`）概念速查](#1-hyperfphp与-hfgo-srcaop概念速查)
2. [`src/aop` 全部公开 API 清单](#2-srcaop-全部公开-api-清单)
3. [快速上手：两种切面声明方式（注释指令 vs 原生 Go `aop.Bind`）](#3-快速上手两种切面声明方式注释指令-vs-原生-go-aopbind)
4. [强类型 `Before` 与 `Guard`（前置改参 / 短路）](#4-强类型-before-与-guard前置改参--短路)
5. [强类型 `Around`（`next` 环绕、可选 `context.Context` 与 `error`）](#5-强类型-aroundnext-环绕可选-contextcontext-与-error)
6. [通用 `Point` 切面（4 种签名矩阵、参数/结果/接收者读写与缓存短路）](#6-通用-point-切面4-种签名矩阵参数结果接收者读写与缓存短路)
7. [静态参数 `.With` 与动态延迟参数 `.WithFunc` / `.WithMetaFunc` / `aop.Lazy[T]`](#7-静态参数-with-与动态延迟参数-withfunc--withmetafunc--aoplazyt)
8. [批量切入 `aop.Match` 与强制上下文约束 `aop.BindWithContext`](#8-批量切入-aopmatch-与强制上下文约束-aopbindwithcontext)
9. [优先级排序、多层组合与跨包切面](#9-优先级排序多层组合与跨包切面)
10. [底层桥接原语与错误哨兵（`Gate` / `Slot` / `Invoke*` / `Err*`）](#10-底层桥接原语与错误哨兵gate--slot--invoke--err)
11. [全部 CLI 命令、参数与排查指南](#11-全部-cli-命令参数与排查指南)
12. [常见编译期校验报错速查](#12-常见编译期校验报错速查)

---

## 1. Hyperf（PHP）与 HF（Go `src/aop`）概念速查

| PHP Hyperf AOP 概念 | HF `src/aop` 对应概念 | 核心差异说明 |
| --- | --- | --- |
| `AbstractAspect` 类 | 普通 Go 包级函数 | 无需继承基类、无需注册到 DI 容器 |
| `public array $classes = [UserService::class . '::get*']` | `var _ = aop.Bind(aop.Match("UserService.Get*"), ...)` | 遵守 Go 按包编译边界，匹配当前包内类型与函数 |
| 方法上贴注解触发切面 | `//hyperf:before` / `//hyperf:aspect` 或 `aop.Bind((*UserService).Get, ...)` | 无需反射与全局注解扫描，IDE 原生跳转与检查 |
| `public ?int $priority = 100` | `priority=100` 或 `aop.Around(fn, 100)` | 数值越大越靠外层（先进入、后退出），默认 `0` |
| `ProceedingJoinPoint $p` | `p aop.Point` | 编译期校验每个 `Arg`/`Result`/`Receiver` 的键名、索引和类型 |
| `$p->className` / `$p->methodName` | `p.Meta()`（`Package` / `Receiver` / `Method`） | 只读值结构体，编译期静态拼装 |
| `$p->getInstance()` | `aop.Receiver[T](p)` | 支持具体类型或接口，编译期校验接收者兼容性 |
| `$p->arguments['keys']['id']` | `aop.Arg[T](p, "id")` / `aop.SetArg(p, "id", val)` | 编译期校验参数名存在且类型精确一致 |
| `$res = $p->process()` | `err := p.Proceed()` / `p.ProceedContext(ctx)` + `aop.Result[T](p, 0)` | 业务结果按 `0, 1, ...` 编号，末尾 `error` 不占结果槽位 |
| 修改返回值再 `return $res` | `aop.SetResult(p, 0, val)` | 缺写任何业务结果时返回 `aop.ErrMissingResult` |
| 动态往切面传上下文/配置 | `.With(...)` / `.WithFunc(...)` / `.WithMetaFunc(...)` + `aop.Lazy[T]` | 编译期校验类型，支持入层求值与按需延迟求值 |
| `runtime/container/proxy/*.proxy.php` | 临时编译文件（用 `hf aop preview` 查看等价 Go 代码） | 不污染业务源码目录，普通 `go build` 不触发织入 |

---

## 2. `src/aop` 全部公开 API 清单

导入路径：`import "github.com/hyperf/hf/src/aop"`（零第三方依赖，仅使用 Go 标准库）。

### 2.1 编译期声明与匹配标记（无运行时状态）

| 符号 | 签名 | 说明 |
| --- | --- | --- |
| `Binding` | `type Binding struct{}` | `Bind` / `BindWithContext` / `Match` 的返回标记类型，仅用于包级 `var _ = ...` |
| `Hook` | `type Hook struct{}` | `Before` / `Around` 及 `.With*` 链式调用的返回标记类型 |
| `Bind[T]` | `func Bind[T any](target T, hooks ...Hook) Binding` | 将本包函数、方法表达式或 `Match(...)` 绑定到切面；**不强制目标带 `context.Context` 或 `error`** |
| `BindWithContext[T]` | `func BindWithContext[T any](target T, hooks ...Hook) Binding` | 同 `Bind`，但编译期强制要求每个命中目标的**首参必须是 `context.Context`** |
| `Match` | `func Match(patterns ...string) Binding` | 在当前包内按通配符 `*` 批量选择目标（如 `"*Service.Get*"`、`"Load*"`）；每个模式必须至少命中一个目标 |
| `Before[F]` | `func Before[F any](fn F, priority ...int) Hook` | 注册前置切面（无返回值）或前置守卫（返回 `error` 短路）；优先级默认 `0` |
| `Around[F]` | `func Around[F any](fn F, priority ...int) Hook` | 注册强类型 `Around`（带 `next`）或通用 `Point` 切面；优先级默认 `0` |
| `(Hook).With` | `func (Hook) With(name string, value any) Hook` | 绑定编译期常量参数到切面同名形参（标量或 `Lazy[T]`） |
| `(Hook).WithFunc` | `func (Hook) WithFunc(name string, fn any) Hook` | 绑定无参动态求值函数 `func() T`（可绑定到 `T`、`any`/接口、`Lazy[T]` 或 `func() T`） |
| `(Hook).WithMetaFunc` | `func (Hook) WithMetaFunc(name string, fn any) Hook` | 绑定带目标元信息的动态求值函数 `func(aop.Meta) T`（可绑定到 `T`、`any`/接口、`Lazy[T]`、`func() T` 或 `func(aop.Meta) T`） |
| `Require` | `func Require(binding Binding) Binding` | 未织入时阻止包初始化 |
| `(Binding).Exclude` | `func (Binding).Exclude(patterns ...string) Binding` | 在 Match 结果中排除指定模式 |
| `AnnotationSpec[A]` | `type AnnotationSpec[A any] struct` | 注解类型与切面集合的关联 |
| `Annotate[A]` | `func Annotate[A any](hooks ...Hook) AnnotationSpec[A]` | 为注解声明切面 |
| `(AnnotationSpec[A]).With` | `func (AnnotationSpec[A]).With(value A) Hook` | 绑定静态注解值 |
| `(AnnotationSpec[A]).WithFunc` | `func (AnnotationSpec[A]).WithFunc(fn func() A) Hook` | 按需提供注解值 |
| `(AnnotationSpec[A]).WithMetaFunc` | `func (AnnotationSpec[A]).WithMetaFunc(fn func(Meta) A) Hook` | 根据目标元数据提供注解值 |
| `Tag[A]` | `func Tag[A any](value A) Hook` | 只附加注解数据 |

### 2.2 延迟求值类型

| 符号 | 签名 | 说明 |
| --- | --- | --- |
| `Lazy[T]` | `type Lazy[T any] struct{ ... }` | 延迟求值容器，切面在函数体内部按需决定何时（以及是否）求值 |
| `LazyOf[T]` | `func LazyOf[T any](fn func() T) Lazy[T]` | 将提供函数包装为 `Lazy[T]`（生成代码调用，也可在单测中手动构造） |
| `LazyValue[T]` | `func LazyValue[T any](v T) Lazy[T]` | 将常量值包装为 `Lazy[T]`，无闭包分配 |
| `(Lazy[T]).Get` | `func (l Lazy[T]) Get() T` | 读取或计算值；由函数支撑时**每次调用都会重新执行提供函数（不缓存/不记忆化）** |

### 2.3 运行时切面类型与 `Point` 访问器

| 符号 | 签名 | 说明 |
| --- | --- | --- |
| `Meta` | `type Meta struct { Package, Receiver, Method string }` | 目标原始声明的包路径、接收者名（如 `*UserService` 或 `""`）和方法名 |
| `Next` | `type Next func(context.Context) error` | 具名函数类型，目标带 `context.Context` 且仅返回 `error` 时的强类型 `next` |
| `Advice` | `type Advice func(context.Context, Point) error` | 具名函数类型，带上下文且返回 `error` 的标准 `Point` 切面函数类型 |
| `Point` | `type Point struct{ ... }` | 单次调用的同步连接点句柄；仅在当前切面返回前有效，禁止异步或保存后复用 |
| `(Point).Meta` | `func (p Point) Meta() Meta` | 读取当前目标元信息；`Point` 过期后返回零值 `Meta{}` |
| `(Point).Proceed` | `func (p Point) Proceed() error` | 委托下一层执行；若目标带 `context.Context`，自动透传当前上下文 |
| `(Point).ProceedContext` | `func (p Point) ProceedContext(ctx context.Context) error` | 使用替换后的 `ctx` 委托下一层；编译期要求目标首参必须为 `context.Context` |
| `Receiver[T]` | `func Receiver[T any](p Point) (T, bool)` | 读取当前方法接收者（`T` 可为精确类型或接收者实现的接口）；编译期校验 |
| `Arg[T]` | `func Arg[T any](p Point, name string) (T, bool)` | 按原始参数名读取入参；编译期校验常量名与精确类型 `T` |
| `SetArg[T]` | `func SetArg[T any](p Point, name string, value T) error` | 在 `Proceed` 之前改写指定入参；委托开始后调用返回 `ErrStarted` |
| `Result[T]` | `func Result[T any](p Point, index int) (T, bool)` | 读取第 `index` 个业务返回值（从 `0` 开始，末尾 `error` 不占序号） |
| `SetResult[T]` | `func SetResult[T any](p Point, index int, value T) error` | 写入或覆写第 `index` 个业务返回值（可用于缓存命中短路或改写下游结果） |
| `Meta.Package` | `field Meta.Package string` | 目标包路径 |
| `Meta.Receiver` | `field Meta.Receiver string` | 接收者名称，普通函数为空 |
| `Meta.Method` | `field Meta.Method string` | 函数或方法名 |
| `Annotation[A]` | `func Annotation[A any](p Point) (A, bool)` | 读取指定类型的注解和存在标志 |
| `Value[T]` | `func Value[T any](p Point) (T, bool)` | 读取唯一业务结果 |
| `SetValue[T]` | `func SetValue[T any](p Point, value T) error` | 写入唯一业务结果 |
| `Error` | `func Error(p Point) error` | 读取当前错误 |
| `SetError` | `func SetError(p Point, err error) error` | 覆盖当前错误 |
| `ClearError` | `func ClearError(p Point) error` | 清除错误，仍需写齐结果 |
| `Return[T]` | `func Return[T any](p Point, value T, err error) error` | 写入单值与错误，调用者负责返回 |

### 2.4 编译生成桥接原语与错误哨兵

| 符号 | 签名 | 说明 |
| --- | --- | --- |
| `Gate` | `type Gate struct{ ... }` | 单层单次调用的原子门控，防止同一层重复委托 |
| `(*Gate).Enter` | `func (g *Gate) Enter() bool` | 原子抢占委托权，仅首次返回 `true`（即使下游报错或 panic 也不重置） |
| `(*Gate).Close` | `func (g *Gate) Close()` | 在 `defer` 中关闭门控，防止被意外留存的 `next` 闭包在切面退出后执行 |
| `Slot` | `type Slot struct{ ... }` | 绑定单个入参名或结果序号到底层栈变量指针 |
| `Input[T]` | `func Input[T any](name string, ptr *T) Slot` | 构造入参槽位（供生成代码及 `Point` 单元测试使用） |
| `Output[T]` | `func Output[T any](index int, ptr *T) Slot` | 构造结果槽位（供生成代码及 `Point` 单元测试使用） |
| `Invoke` | `func Invoke(meta Meta, recv any, written []bool, advice func(Point) error, next func() error, slots ...Slot) error` | 无 `ctx` 目标 + 返回 `error` 的 `Point` 切面桥接 |
| `InvokeVoid` | `func InvokeVoid(meta Meta, recv any, written []bool, advice func(Point), next func() error, slots ...Slot) error` | 无 `ctx` 目标 + 无返回值 `Point` 切面桥接（默认保留下游错误） |
| `InvokeContext` | `func InvokeContext(ctx context.Context, meta Meta, recv any, written []bool, advice Advice, next Next, slots ...Slot) error` | 带 `ctx` 目标 + 返回 `error` 的 `Point` 切面桥接 |
| `InvokeContextVoid` | `func InvokeContextVoid(ctx context.Context, meta Meta, recv any, written []bool, advice func(context.Context, Point), next Next, slots ...Slot) error` | 带 `ctx` 目标 + 无返回值 `Point` 切面桥接（默认保留下游错误） |
| `ErrNextCalled` | `var ErrNextCalled = errors.New(...)` | 重复委托时，`Proceed`、`ProceedContext` 和带末尾 `error` 的强类型 `next` 返回该错误。无末尾 `error` 的强类型 `next` 会 panic |
| `ErrBinding` | `var ErrBinding = errors.New(...)` | `SetArg` / `SetResult` 找不到槽位或类型不匹配时返回 |
| `ErrStarted` | `var ErrStarted = errors.New(...)` | 在 `Proceed` / `ProceedContext` 开始后尝试 `SetArg` 时返回 |
| `ErrMissingResult` | `var ErrMissingResult = errors.New(...)` | 切面成功短路（返回 `nil`）但未写全所有业务返回值槽位时返回 |
| `ErrExpired` | `var ErrExpired = errors.New(...)` | 在切面已退出后继续调用留存的 `Point` 方法时返回 |
| `ErrNoContext` | `var ErrNoContext = errors.New(...)` | 对不带 `context.Context` 的目标在运行时直接调用 `ProceedContext` 时返回（织入期也会提前报错） |
| `Ann[A]` | `func Ann[A any](value A) Slot` | 构造注解槽位 |
| `PointFrame` | `type PointFrame struct` | 生成入口的一次性调用帧 |
| `(*PointFrame).Invoke` | `func (*PointFrame).Invoke(meta *Meta, recv any, written []bool, advice func(Point) error, next func() error, slots ...Slot) error` | 调用返回错误的切面 |
| `(*PointFrame).InvokeVoid` | `func (*PointFrame).InvokeVoid(meta *Meta, recv any, written []bool, advice func(Point), next func() error, slots ...Slot) error` | 调用无返回值切面 |
| `(*PointFrame).InvokeContext` | `func (*PointFrame).InvokeContext(ctx context.Context, meta *Meta, recv any, written []bool, advice Advice, next Next, slots ...Slot) error` | 传递上下文并调用返回错误的切面 |
| `(*PointFrame).InvokeContextVoid` | `func (*PointFrame).InvokeContextVoid(ctx context.Context, meta *Meta, recv any, written []bool, advice func(context.Context, Point), next Next, slots ...Slot) error` | 传递上下文并调用无返回值切面 |

---

## 3. 快速上手：两种切面声明方式（注释指令 vs 原生 Go `aop.Bind`）

### 3.1 方式 A：注释指令 `//hyperf:before` 与 `//hyperf:aspect`

适合单方法就近标注，支持直接和 HF 现有指令（`//hyperf:provide`、`//hyperf:route`、`//hyperf:command`、`//hyperf:listen`）写在一起：

~~~go
package users

import "strings"

type Service struct{}

func Trim(name *string) {
	*name = strings.TrimSpace(*name)
}

//hyperf:before Trim priority=20
func (s *Service) Normalize(name string) string {
	return name
}
~~~

- 指令格式：`//hyperf:before <函数名或包别名.导出函数> [priority=整数] [选项名=Go字面量 ...]`
- `//hyperf:aspect <函数名或包别名.导出函数> [priority=整数] [选项名=Go字面量 ...]`
- 字面量支持：Go 双引号/反引号字符串、布尔值（`true`/`false`）、带符号整数和浮点数。表达式与函数提供者请使用方式 B。

### 3.2 方式 B：原生 Go 声明 `var _ = aop.Bind(...)`

推荐用于跨包切面、批量匹配（`Match`）、IDE 重构/跳转以及动态参数（`WithFunc`/`WithMetaFunc`）：

~~~go
package users

import (
	"github.com/hyperf/hf/src/aop"
	"strings"
)

type Service struct{}

func Trim(name *string) {
	*name = strings.TrimSpace(*name)
}

func (s *Service) Normalize(name string) string {
	return name
}

var _ = aop.Bind((*Service).Normalize, aop.Before(Trim, 20))
~~~

- **切入对象**：可以是本包函数名（`LoadUser`）、本包方法表达式（`(*Service).Normalize` 或 `Service.Normalize`），或者批量选择器 `aop.Match(...)`。
- **禁止**：绑定的方法值（如 `svc.Normalize`）、运行时变量或匿名切面函数字面量，编译期都会直接报错。

### 3.3 要求指定绑定必须织入

把关键绑定写为 `var _ = aop.Require(aop.Bind(Transfer, aop.Before(Authorize)))`，也可包裹 BindWithContext。仅在代理验证并生成包装代码后，才会从临时编译输入移除保护。普通 `go build` 可以完成编译，但产物运行到该包初始化时会 panic，执行该包的普通测试也会失败。请使用 `hf go test`、`hf go run` 或 `hf build`。没有导入该包的程序不会执行保护。纯元数据 Tag 单独声明，受保护的批量注解不能被覆盖。

---

## 4. 强类型 `Before` 与 `Guard`（前置改参 / 短路）

### 4.1 Hyperf（PHP）对应写法

~~~php
// PHP Hyperf：在 process() 调用前改写参数，或提前返回错误短路
class TrimAndGuardAspect extends AbstractAspect {
    public array $classes = [UserService::class . '::Create'];
    public function process(ProceedingJoinPoint $jp) {
        $name = trim($jp->arguments['keys']['name']);
        $jp->arguments['keys']['name'] = $name;
        if ($name === '') {
            throw new InvalidArgumentException('empty name');
        }
        return $jp->process();
    }
}
~~~

### 4.2 HF Go 写法

按**形参名**自动匹配目标参数（顺序无关）：
- 形参类型与目标参数 `T` 相同：按值传入（只读）；
- 形参类型为 `*T`：传入目标参数地址（可原地改写）；
- 返回值为空：`Before`；返回 `error`：`Guard`（返回非 `nil` 错误时立即短路，不再调用后续切面和目标体，要求目标末尾结果也是 `error`）。

~~~go
package users

import (
	"errors"
	"strings"
)

// Before：无返回值，通过 *string 原地修改目标的 name 参数
func Trim(name *string) {
	*name = strings.TrimSpace(*name)
}

// Guard：返回 error，校验不通过时短路后续逻辑
func RequireName(name string) error {
	if name == "" {
		return errors.New("empty name")
	}
	return nil
}

type User struct{ Name string }
type Service struct{}

//hyperf:before Trim priority=20
//hyperf:before RequireName priority=10
func (s *Service) Create(name string) (User, error) {
	return User{Name: name}, nil
}
~~~

### 4.3 编译期织入后的等价 Go 代码

~~~go
package users

func (hf_recv *Service) Create(hf_arg0 string) (User, error) {
	Trim(&hf_arg0)
	if hf_err := RequireName(hf_arg0); hf_err != nil {
		var hf_out0 User
		return hf_out0, hf_err
	}
	return hf_body0(hf_recv, hf_arg0)
}

// Extracted body
//hyperf:before Trim priority=20
//hyperf:before RequireName priority=10
func hf_body0(s *Service, name string) (User, error) {
	return User{Name: name}, nil
}
~~~

---

## 5. 强类型 `Around`（`next` 环绕、可选 `context.Context` 与 `error`）

强类型 `Around` 在形参中声明名为 `next` 的回调，其返回值列表必须与目标完全一致，入参支持两种形态：
- **形态 1（无上下文）**：`next func() (目标返回值列表)` —— 适用于**任何目标**（不要求目标有 `context.Context` 或 `error`）；
- **形态 2（透传/替换上下文）**：`next func(context.Context) (目标返回值列表)`（仅返回 `error` 时可简写为 `aop.Next`） —— 要求目标首参为 `context.Context`。

### 5.1 无 `ctx`、无 `error` 的纯函数环绕

~~~go
package mathx

import (
	"fmt"
	"github.com/hyperf/hf/src/aop"
)

// 强类型 Around：自动绑定参数 a、b 与无参 next
func LogAdd(a, b int, next func() int) int {
	res := next()
	fmt.Printf("Add(%d, %d) = %d\n", a, b, res)
	return res
}

func Add(a, b int) int { return a + b }

var _ = aop.Bind(Add, aop.Around(LogAdd))
~~~

**编译后等价 Go 代码**：

~~~go
package mathx

import hf_pkg0 "github.com/hyperf/hf/src/aop"

func Add(hf_arg0 int, hf_arg1 int) int {
	var hf_gate hf_pkg0.Gate
	defer hf_gate.Close()
	hf_next := func() int {
		if !hf_gate.Enter() {
			panic(hf_pkg0.ErrNextCalled)
		}
		return hf_body0(hf_arg0, hf_arg1)
	}
	return LogAdd(hf_arg0, hf_arg1, hf_next)
}

// Extracted body
func hf_body0(a, b int) int { return a + b }
~~~

### 5.2 带 `context.Context` 与 `error` 的环绕（支持替换 `ctx` 与 `aop.Next`）

~~~go
package orders

import (
	"context"
	"github.com/hyperf/hf/src/aop"
)

type traceKey struct{}

// 目标只返回 error 时，next 类型可直接写为 aop.Next（即 func(context.Context) error）
func WithRequestTag(ctx context.Context, next aop.Next) error {
	child := context.WithValue(ctx, traceKey{}, "order-flow")
	return next(child)
}

func Cancel(ctx context.Context, orderID string) error {
	return nil
}

var _ = aop.Bind(Cancel, aop.Around(WithRequestTag))
~~~

**编译后等价 Go 代码**：

~~~go
package orders

import hf_pkg0 "context"
import hf_pkg1 "github.com/hyperf/hf/src/aop"

func Cancel(hf_arg0 hf_pkg0.Context, hf_arg1 string) error {
	var hf_gate hf_pkg1.Gate
	defer hf_gate.Close()
	hf_next := func(hf_arg0 hf_pkg0.Context) error {
		if !hf_gate.Enter() {
			return hf_pkg1.ErrNextCalled
		}
		return hf_body0(hf_arg0, hf_arg1)
	}
	return WithRequestTag(hf_arg0, hf_next)
}

// Extracted body
func hf_body0(ctx context.Context, orderID string) error {
	return nil
}
~~~

---

## 6. 通用 `Point` 切面（4 种签名矩阵、参数/结果/接收者读写与缓存短路）

当一个切面需要复用到**参数列表和返回值各不相同的多个方法**上时（类似 Hyperf 的 `ProceedingJoinPoint`），使用 `aop.Point`。编译器会在织入阶段检查切面体内对 `Point` 的每一次访问。

### 6.1 `Point` 切面的 4 种合法签名矩阵

| 切面签名 | 目标是否要求首参 `context.Context` | 目标是否要求末尾返回值 `error` | 下游 `error` 处理 | 典型场景 |
| --- | --- | --- | --- | --- |
| `func(p aop.Point, opts...)` | 否 | 否 | 切面内可用 `err := p.Proceed()` 观察，桥接层默认保留下游错误 | 最通用日志、耗时统计、入参审计（适用于受支持的目标） |
| `func(p aop.Point, opts...) error` | 否 | **是** | 由切面返回值决定（可吞错、包装错、短路报错） | 无 `ctx` 服务的鉴权、错误包装、短路 |
| `func(ctx context.Context, p aop.Point, opts...)` | **是** | 否 | 默认保留下游错误，支持 `p.ProceedContext(child)` | 需要读取/派生 `ctx` 的无错或有错方法 |
| `func(ctx context.Context, p aop.Point, opts...) error` | **是** | **是** | 由切面返回值决定，支持 `p.ProceedContext(child)` | 缓存、事务、分布式锁、限流等完整环绕切面 |

### 6.2 完整示例：缓存切面（`Meta` + `Receiver` + `Arg` + `SetArg` + `Result` + `SetResult` + `ProceedContext`）

**Hyperf（PHP）对应写法**：

~~~php
class CacheAspect extends AbstractAspect {
    public array $classes = [UserService::class . '::Find'];
    public function process(ProceedingJoinPoint $jp) {
        $svc = $jp->getInstance();
        $id = $jp->arguments['keys']['id'];
        if (isset($svc->cache[$id])) {
            return $svc->cache[$id]; // 缓存命中短路
        }
        $user = $jp->process();
        $svc->cache[$id] = $user;
        return $user;
    }
}
~~~

**HF Go 写法**：

~~~go
package users

import (
	"context"
	"log/slog"

	"github.com/hyperf/hf/src/aop"
)

type User struct {
	ID   int64
	Name string
}

// 接收者接口：只要目标接收者实现该接口即可复用本切面
type cacheHolder interface {
	Cache() map[int64]User
}

type Service struct {
	cache map[int64]User
}

// 单线程演示。并发使用时应对缓存读写加锁。
func NewService() *Service { return &Service{cache: make(map[int64]User)} }

func (s *Service) Cache() map[int64]User { return s.cache }

// Point 切面：编译器在织入时静态验证 Receiver、Arg、Result、SetResult 的类型与范围
func CacheRead(ctx context.Context, p aop.Point) error {
	meta := p.Meta() // {Package: ".../users", Receiver: "*Service", Method: "Find"}
	holder, ok := aop.Receiver[cacheHolder](p)
	id, hasID := aop.Arg[int64](p, "id")
	if !ok || !hasID {
		return aop.ErrBinding
	}
	if u, hit := holder.Cache()[id]; hit {
		slog.InfoContext(ctx, "cache hit", "method", meta.Method, "id", id)
		// 短路返回：写入第 0 个业务结果并直接返回 nil，不调用 p.Proceed()
		return aop.SetResult(p, 0, u)
	}
	// 可在 Proceed 前改写入参，例如：_ = aop.SetArg(p, "id", id)
	// 用派生 ctx 委托下一层（若无需替换 ctx 直接调用 p.Proceed()）
	if err := p.ProceedContext(ctx); err != nil {
		return err
	}
	if u, ok := aop.Result[User](p, 0); ok {
		holder.Cache()[id] = u
	}
	return nil
}

//hyperf:aspect CacheRead
func (s *Service) Find(ctx context.Context, id int64) (User, error) {
	return User{ID: id, Name: "db-user"}, nil
}
~~~

**编译期织入后的等价 Go 代码**：

~~~go
package users

import hf_pkg0 "context"
import hf_pkg1 "github.com/hyperf/hf/src/aop"

var hf_body0Meta = hf_pkg1.Meta{Package: "example.org/demo/modules/cache", Receiver: "*Service", Method: "Find"}

func (hf_recv *Service) Find(hf_arg0 hf_pkg0.Context, hf_arg1 int64) (User, error) {
	var hf_result struct {
		point   hf_pkg1.PointFrame
		v0      User
		written [1]bool
	}
	hf_err := hf_result.point.InvokeContext(hf_arg0,
		&hf_body0Meta,
		hf_recv, hf_result.written[:],
		CacheRead,
		func(hf_arg0 hf_pkg0.Context) error {
			var hf_err error
			hf_result.v0, hf_err = hf_body0(hf_recv, hf_arg0, hf_arg1)
			hf_result.written[0] = true
			return hf_err
		},
		hf_pkg1.Input("id", &hf_arg1),
		hf_pkg1.Output(0, &hf_result.v0),
	)
	return hf_result.v0, hf_err
}

// Extracted body
//hyperf:aspect CacheRead
func hf_body0(s *Service, ctx context.Context, id int64) (User, error) {
	return User{ID: id, Name: "db-user"}, nil
}
~~~

### 6.3 最通用无 `ctx` / 无返回值 `Point` 切面示例

~~~go
package audit

import (
	"fmt"
	"github.com/hyperf/hf/src/aop"
)

// 可织入普通函数：不管目标有没有 context.Context 或 error 返回值
func TraceCall(p aop.Point) {
	err := p.Proceed()
	fmt.Printf("called %s.%s err=%v\n", p.Meta().Receiver, p.Meta().Method, err)
}

func Calc(x int) int { return x * 2 }

var _ = aop.Bind(Calc, aop.Around(TraceCall))
~~~

**编译后等价 Go 代码**：

~~~go
package audit

import hf_pkg0 "github.com/hyperf/hf/src/aop"

var hf_body0Meta = hf_pkg0.Meta{Package: "example.org/demo/modules/audit", Receiver: "", Method: "Calc"}

func Calc(hf_arg0 int) int {
	var hf_result struct {
		point   hf_pkg0.PointFrame
		v0      int
		written [1]bool
	}
	hf_err := hf_result.point.InvokeVoid(
		&hf_body0Meta,
		nil, hf_result.written[:],
		TraceCall,
		func() error {
			hf_result.v0 = hf_body0(hf_arg0)
			hf_result.written[0] = true
			return nil
		},
	)
	if hf_err != nil {
		panic(hf_err)
	}
	return hf_result.v0
}

// Extracted body
func hf_body0(x int) int { return x * 2 }
~~~

### 6.4 Point 单值和错误控制

仅有一个业务结果时可用 `aop.Value[T](p)` 和 `aop.SetValue(p, v)`。有末尾 error 时，`aop.Error(p)` 读取当前错误，`aop.SetError(p, err)` 覆盖错误，`aop.ClearError(p)` 清错。对 `(T, error)`，可用 `return aop.Return(p, v, err)` 直接结束切面。无返回值切面应在调用后自行 return。

无返回值切面默认透传下游错误。返回 error 的切面可直接返回 Proceed 的结果，也可以返回 nil 处理下游错误。Proceed 会更新当前错误，覆盖此前的设置。切面显式返回非 nil 错误时以该错误为准。否则显式设置的错误生效。成功结束仍需写齐业务结果，清错不会跳过该检查。多值场景继续使用 Result 和 SetResult。

---

## 7. 静态参数 `.With` 与动态延迟参数 `.WithFunc` / `.WithMetaFunc` / `aop.Lazy[T]`

同一个切面函数可以挂载到多个方法上，通过**按形参名绑定配置**为不同入口传入不同常量或动态求值逻辑。

### 7.1 三种传参方式对比

| 绑定方法 | 传入实参 | 切面可声明的形参类型 | 求值时机 |
| --- | --- | --- | --- |
| `.With("k", constVal)` | 编译期常量（`string` / `bool` / 整数 / 浮点） | 兼容标量 `T` 或 `aop.Lazy[T]` | 编译期直接内联常量（`Lazy[T]` 生成零闭包 `aop.LazyValue[T](lit)`） |
| `.WithFunc("k", fn)` | 非 nil 的 `func() T`（包级函数、泛型实例化函数或闭包） | ① `T` 或接口/`any`（入层自动调用 `fn()`）<br>② `aop.Lazy[T]`（切面内 `k.Get()` 按需调用）<br>③ `func() T`（原样透传函数给切面） | ① 进入切面层时每次调用<br>②/③ 由切面体自主控制是否调用及调用次数 |
| `.WithMetaFunc("k", fn)` | 非 nil 的 `func(aop.Meta) T` | ① `T` 或接口/`any`（入层调用 `fn(meta)`）<br>② `aop.Lazy[T]`（`k.Get()` 时调用 `fn(meta)`）<br>③ `func() T`（绑定好 `meta` 的闭包）<br>④ `func(aop.Meta) T`（原样透传） | 同上，且可动态读取目标 `Package`/`Receiver`/`Method` |

### 7.2 完整示例（静态 + 动态即时 + `Lazy[T]` 延迟 + `Meta` 动态）

~~~go
package billing

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperf/hf/src/aop"
)

// 同一切面同时接收：静态常量 level、即时动态值 reqTime、按需延迟值 label、函数透传 tagFn
func Audit(
	ctx context.Context,
	p aop.Point,
	level string,
	reqTime time.Time,
	label aop.Lazy[string],
	tagFn func() string,
) error {
	err := p.Proceed()
	if err != nil {
		// 仅在出错时才调用 label.Get() 与 tagFn()
		slog.ErrorContext(ctx, "failed",
			"level", level,
			"at", reqTime,
			"label", label.Get(),
			"tag", tagFn(),
			"err", err,
		)
	}
	return err
}

func now() time.Time               { return time.Now() }
func buildLabel(m aop.Meta) string { return m.Receiver + "." + m.Method }

type Service struct{}

func (s *Service) Charge(ctx context.Context, amount int64) error { return nil }

var _ = aop.Bind(
	(*Service).Charge,
	aop.Around(Audit).
		With("level", "high").
		WithFunc("reqTime", now).
		WithMetaFunc("label", buildLabel).
		WithMetaFunc("tagFn", func(m aop.Meta) string { return "svc:" + m.Method }),
)
~~~

### 7.3 编译期织入后的等价 Go 代码（含闭包源码保序提升）

当传入 `.WithFunc` / `.WithMetaFunc` 的是闭包或其他非函数符号表达式时，织入器会在原声明文件的临时副本中按源码顺序将其提升为包级变量 `var hf_fn0 = ...`（保留原文件所有 `import` 且包初始化只执行一次，多目标命中 `Match` 时共享同一变量）：

~~~go
package billing

import hf_pkg0 "context"
import hf_pkg1 "github.com/hyperf/hf/src/aop"

var hf_body0Meta = hf_pkg1.Meta{Package: "example.org/demo/modules/billing", Receiver: "*Service", Method: "Charge"}

func (hf_recv *Service) Charge(hf_arg0 hf_pkg0.Context, hf_arg1 int64) error {
	var hf_result struct {
		point   hf_pkg1.PointFrame
		written [0]bool
	}
	hf_err := hf_result.point.InvokeContext(hf_arg0,
		&hf_body0Meta,
		nil, hf_result.written[:],
		func(hf_ctx hf_pkg0.Context, hf_point hf_pkg1.Point) error {
			return Audit(hf_ctx, hf_point, "high", now(), hf_pkg1.LazyOf(func() string { return buildLabel(hf_body0Meta) }), func() string { return hf_fn0(hf_body0Meta) })
		},
		func(hf_arg0 hf_pkg0.Context) error {
			return hf_body0(hf_recv, hf_arg0, hf_arg1)
		},
	)
	return hf_err
}

// Extracted body
func hf_body0(s *Service, ctx context.Context, amount int64) error { return nil }

// Provider
var hf_fn0 = func(m aop.Meta) string { return "svc:" + m.Method }
~~~

---

## 8. 批量切入 `aop.Match` 与强制上下文约束 `aop.BindWithContext`

### 8.1 Hyperf（PHP）对应写法

~~~php
class AuditAspect extends AbstractAspect {
    public array $classes = [
        '*Service::Get*',
        'UserService::find',
    ];
    public function process(ProceedingJoinPoint $jp) {
        return $jp->process();
    }
}
~~~

### 8.2 HF Go 写法

~~~go
package catalog

import (
	"context"
	"github.com/hyperf/hf/src/aop"
)

type ProductService struct{}

func (s *ProductService) GetItem(ctx context.Context, id int64) error { return nil }
func (s *ProductService) GetList(ctx context.Context) error           { return nil }
func (s *ProductService) find(ctx context.Context, id int64) error    { return nil }
func LoadDefaults()                                                   {}

func Log(p aop.Point, scene string) {
	_ = p.Proceed()
}

// 1. BindWithContext：强制所有命中的方法首参必须是 context.Context（否则编译报错）
var _ = aop.BindWithContext(
	aop.Match("*Service.Get*", "ProductService.find"),
	aop.Around(Log, 50).With("scene", "query"),
)

// 2. 不含点的模式只匹配包级函数（不会匹配结构体方法）
var _ = aop.Bind(
	aop.Match("Load*"),
	aop.Around(Log).With("scene", "boot"),
)
~~~

**`aop.Match` 匹配规则**：
- 仅在声明所在包内展开（遵循 Go 按包独立编译原则）。
- 仅支持 `*` 通配符，`*` **不会跨越 `.`**；含 `.` 只匹配方法（值接收者与指针接收者统一按类型名匹配，包含私有方法，不跟随嵌入提升方法），不含 `.` 只匹配包级函数（自动跳过 `_` 和 `init`）。
- **零命中报错**：每个模式必须至少命中 1 个目标，防止重构改名后规则静默失效。
- 同一次 `Match` 内多个模式重叠命中同一目标只织入一次；不同独立声明对同一目标重复绑定同一切面会编译报错。

### 8.3 排除批量匹配的目标

`aop.Bind(aop.Match("Service.Get*").Exclude("Service.GetHealth"), aop.Before(Log))` 在校验切面签名前排除 GetHealth。每个排除模式都必须命中该规则的目标，且至少保留一个目标。独立 Bind 仍然生效。用 `hf aop explain` 或 `hf aop usages` 查看保留目标的 exclude 列表和绑定位置。

---

## 9. 优先级排序、多层组合与跨包切面

### 9.1 执行顺序规则

- 按 `priority` **从大到小**进入，返回时**逆序退出**（洋葱模型）。
- 同优先级时，按编译输入文件顺序及文件内声明位置排序。
- 默认优先级为 `0`。

~~~go
package chain

import "github.com/hyperf/hf/src/aop"

type Service struct{}

func (*Service) Process() { println("body") }
func Outer(p aop.Point)   { println("outer"); _ = p.Proceed() }
func Inner(p aop.Point)   { println("inner"); _ = p.Proceed() }

// 执行顺序：Outer(100) 进入 -> Inner(10) 进入 -> Body -> Inner(10) 退出 -> Outer(100) 退出
var _ = aop.Bind(
	(*Service).Process,
	aop.Around(Inner, 10),
	aop.Around(Outer, 100),
)
~~~

### 9.2 跨包切面（复用公共策略包）

切面函数只需是导入包中的**导出包级函数**，在业务包中正常 `import` 即可（支持导入别名；在注释指令中使用限定名时，目标文件必须已导入该包，匿名导入 `import _ "..."` 时使用包声明名）：

~~~go
// 文件：modules/policy/audit.go
package policy

import "github.com/hyperf/hf/src/aop"

func Audit(p aop.Point, event string) {
	_ = p.Proceed()
}
~~~

~~~go
// 文件：modules/orders/service.go
package orders

import (
	"example.org/demo/modules/policy"
	"github.com/hyperf/hf/src/aop"
)

type Service struct{}

func (s *Service) Submit(id string) {}

// 方式一：Go 原生声明
var _ = aop.Bind((*Service).Submit, aop.Around(policy.Audit, 20).With("event", "submit"))

// 方式二：注释指令（本文件已 import policy）
//
//hyperf:aspect policy.Audit priority=20 event="submit"
func (s *Service) Cancel(id string) {}
~~~

> **跨包热缓存保证**：编译代理会为导出 `Point` 切面的包加入仅存在于临时编译输入的常量 `HF_AOP_Stamp_<sha256>`，让依赖方感知导出数据变化，包括本地 replace 的切面包。即使修改了 `policy.Audit` 中会被编译器优化掉的代码，也会自动触发上游调用方重新校验。

### 9.3 用 Go 类型声明注解

在导入了 `github.com/hyperf/hf/src/aop` 的业务包中，定义具名的非接口类型，并在包级变量上声明关联。GetOne 的 detail 覆盖批量配置，Public 标签使它跳过打印。GetList 打印 default。

~~~go
package annotated

import "github.com/hyperf/hf/src/aop"

type Audit struct{ Name string }
type Public struct{}

func record(p aop.Point, cfg Audit) {
	if _, public := aop.Annotation[Public](p); !public {
		println(cfg.Name)
	}
	_ = p.Proceed()
}

var Policy = aop.Annotate[Audit](aop.Around(record))

func GetOne()  {}
func GetList() {}

var _ = aop.Bind(aop.Match("Get*"), Policy.With(Audit{Name: "default"}))
var _ = aop.Bind(GetOne, Policy.With(Audit{Name: "detail"}), aop.Tag(Public{}))
~~~

显式绑定覆盖同类型的批量默认值，同级重复报错。Tag 只提供元数据。直接参数可用 Audit 或 `aop.Lazy[Audit]`，参数名不可遮蔽业务参数。With 在包初始化时求值，WithFunc 和 WithMetaFunc 在读取时求值，多次读取可能重复调用提供者。Annotation 返回浅拷贝，未绑定或过期时第二个返回值为 false。

定义变量只用于静态绑定，不可重新赋值或取地址。跨包使用时，将导出的 Policy、注解类型及其切面函数放在同一个主模块的组件包中，切面函数可以私有。用 `hf aop usages Audit` 查看命中目标。

---

## 10. 底层桥接原语与错误哨兵（`Gate` / `Slot` / `Invoke*` / `Err*`）

除切面业务开发外，在为自定义通用 `Point` 切面编写**不依赖编译织入的快速单元测试**时，可以直接使用底层桥接原语：

~~~go
package policy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperf/hf/src/aop"
)

func TestPointAdviceDirectly(t *testing.T) {
	// 1. 直接测试带 ctx + error 的 Point 切面（InvokeContext / Input / Output）
	id := int64(42)
	var out string
	var written [1]bool

	myAdvice := func(ctx context.Context, p aop.Point) error {
		v, ok := aop.Arg[int64](p, "id")
		if !ok {
			return aop.ErrBinding
		}
		if err := aop.SetArg(p, "id", v+1); err != nil {
			return err
		}
		if err := p.ProceedContext(ctx); err != nil {
			return err
		}
		// 委托结束后再改参数返回 ErrStarted
		if err := aop.SetArg(p, "id", int64(99)); !errors.Is(err, aop.ErrStarted) {
			t.Fatalf("expected ErrStarted, got %v", err)
		}
		// 第二次委托返回 ErrNextCalled
		if err := p.Proceed(); !errors.Is(err, aop.ErrNextCalled) {
			t.Fatalf("expected ErrNextCalled, got %v", err)
		}
		got, _ := aop.Result[string](p, 0)
		return aop.SetResult(p, 0, got+"!")
	}

	err := aop.InvokeContext(
		t.Context(),
		aop.Meta{Package: "example.org/p", Receiver: "*Svc", Method: "Read"},
		nil,
		written[:],
		myAdvice,
		func(ctx context.Context) error {
			out, written[0] = "ok", true
			return nil
		},
		aop.Input("id", &id),
		aop.Output(0, &out),
	)
	if err != nil || id != 43 || out != "ok!" {
		t.Fatalf("err=%v id=%d out=%q", err, id, out)
	}

	// 2. 直接测试无 ctx 桥接（Invoke / InvokeVoid / InvokeContextVoid）与 ErrNoContext
	err = aop.Invoke(
		aop.Meta{Method: "Calc"},
		nil,
		nil,
		func(p aop.Point) error {
			if !errors.Is(p.ProceedContext(t.Context()), aop.ErrNoContext) {
				t.Fatal("expected ErrNoContext")
			}
			return p.Proceed()
		},
		func() error { return nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	// 3. 测试 LazyOf / LazyValue / Lazy.Get
	lConst := aop.LazyValue("fixed")
	lDyn := aop.LazyOf(func() string { return "dynamic" })
	if lConst.Get() != "fixed" || lDyn.Get() != "dynamic" {
		t.Fatal("unexpected lazy values")
	}

	// 4. 测试 Gate.Enter / Gate.Close
	var g aop.Gate
	if !g.Enter() || g.Enter() {
		t.Fatal("Gate.Enter must succeed exactly once")
	}
	g.Close()
}
~~~

### 10.1 生成代码的调用帧

生成的最外层 Point 调用使用一次性的 `aop.PointFrame`，与业务结果共同分配。包级元数据只供生成代码读取。只有切面调用 Receiver 时才会传递接收者。原有 Invoke 系列函数继续可用。不要缓存或复用已经结束的调用帧。

---

## 11. 全部 CLI 命令、参数与排查指南

### 11.1 `hf go <build|run|test> [ARG...]`（开发与测试入口）

自动挂载 `-toolexec` 编译代理，常用参数沿用原生 `go` 命令的写法：

~~~sh
# 运行带 AOP 织入的应用或命令
hf go run . catalog read 42

# 运行带 AOP 织入的单元测试（支持 -race、-cover、-tags、-count、-run 等标准参数）
hf go test -race -count=1 ./...
hf go test -tags=integration ./modules/orders

# 使用 -C 指定目标模块目录（会保持 -C 位于最前）
hf go test -C ./services/billing -race ./...

# 使用自定义 modfile 或 go.work 多模块工作区
hf go build -modfile=go.custom.mod ./...

# 向目标程序传递字面参数（含 -- 或 -args 后的参数原样透传）
hf go test ./modules/catalog -args -test.v
hf go build -o ./bin/app .
~~~

**注意事项**：
- **不要与裸 `go` 混用预期**：原生 `go run` / `go test` / `go build` 不会触发编译期织入，带 `Require` 的包会在初始化时 panic；需要执行切面时请使用 `hf go` 或 `hf build`。
- **源码覆盖限制**　为保证跨包切面分析和编译读取同一份源码，`hf go` 拒绝命令行或 `GOFLAGS` 中的 `-overlay`。请在独立工作目录中直接修改源码再构建。
- **`-toolexec` 冲突保护**：若命令行或 `GOFLAGS` 中已经指定了 `-toolexec`，`hf go` 会直接报错拒绝，避免静默覆盖。


### 11.2 `hf build [DIR]`（生产发布构建）

~~~sh
hf build .
~~~

- 若项目依赖了 `github.com/hyperf/hf/src/aop` 或存在 `//hyperf:before` / `//hyperf:aspect` 指令：
  1. 构建前自动执行全量静态 AOP 校验（任何签名错误、动态键或异步 `Point` 会直接中断发布）；
  2. 自动注入 `-toolexec` 编译代理产出已织入的 `dist/app` 与 `dist/SHA256SUMS`；
  3. 配合 `-trimpath` 自动剥离项目路径与临时织入目录，不向发布二进制泄露构建路径。
- 若项目未使用编译期 AOP，则保持零额外开销，行为与原先完全一致。

### 11.3 `hf check [DIR]` 与 `hf doctor [DIR]`（静态校验与环境诊断）

~~~sh
hf check .
hf doctor .
~~~

- 在检查装配清单之后，若项目使用了 `src/aop` 或 `//hyperf:before`/`//hyperf:aspect`，会自动做一次全量编译期静态校验（不生成二进制、不写任何文件）。
- `hf doctor .` 在项目启用 AOP 且校验通过时会输出 `aop OK`。

### 11.4 `hf aop explain|usages|preview`（静态查询与代码预览）

三条排查命令与真实编译**共用同一套绑定计划和代码生成器**，不写入项目源码：

| 命令 | 用法 | 作用 |
| --- | --- | --- |
| `hf aop explain` | `hf aop explain [PACKAGE] <Type.method\|function>` | 查看目标的实际切面执行顺序（按优先级降序）、定义行、绑定行、命中模式和每个参数的绑定方式 |
| `hf aop usages` | `hf aop usages [PACKAGE] <advice-or-annotation>` | 反查某个切面命中了哪些包、类型、方法及配置值 |
| `hf aop preview` | `hf aop preview [PACKAGE] <Type.method\|function>` | 打印编译器实际生成的入口包装函数、抽出的原体以及提升的 `// Provider` 变量 |

`[PACKAGE]` 省略时默认扫描 `./...`。当短名称在多个包中存在歧义时，命令会返回非零状态并列出候选全限定名。

~~~sh
hf aop explain ./modules/catalog Reader.ReadOne
hf aop usages ./modules/catalog guard
hf aop preview ./modules/catalog Reader.ReadOne
~~~

以[迁移后的 Reader](aop-migration.md) 为例，先执行优先级 100 的 audit，再执行优先级 10 的 guard。反查注解时也可将 guard 换成注解类型名。

### 11.5 从业务签名生成切面

用法为 `hf aop gen [--kind before|guard|around|point] [--name NAME] [--dry-run] [PACKAGE] TARGET`。选项放在位置参数前，默认生成 point。

在模块内选择一个包和一个函数或方法。默认生成 Point 切面，支持 before、guard、around、point。Guard 要求目标有末尾 error。命令先校验绑定，再创建独立的 `aop_<名称>_hook.go`，不会覆盖已有文件。

~~~sh
hf aop gen --dry-run --kind around --name Audit ./modules/catalog Reader.ReadOne
hf aop gen --kind around --name Audit ./modules/catalog Reader.ReadOne
hf go test ./modules/catalog
~~~

模板使用显式 Bind。包参数省略时使用当前包。请对业务源码中的普通方法使用该命令，避免直接编辑生成物。

### 11.6 同步可读的织入快照

使用 `hf aop sync [PACKAGE]` 在目标文件末尾生成注释，`hf aop sync --check [PACKAGE]` 只检查是否过期，`hf aop clean [PACKAGE]` 清理。省略包时选择当前目录的 `./...`。仅处理主模块当前构建选中的非测试源码。不要将 cgo 生成的临时文件作为回写目标。请勿手改标记块。快照供阅读，不会令原生 Go 构建执行切面。

也可显式运行 `hf go test --aop-annotate ./...`。开关紧跟 build、run 或 test，在执行之前对 `./...` 同步快照。默认不会回写，内容无变化时保留文件和修改时间。

---

## 12. 常见编译期校验报错速查

| 报错关键词 | 原因 | 解决方法 |
| --- | --- | --- |
| `import "github.com/hyperf/hf/src/aop" in the target package` | 目标包使用了 `//hyperf:aspect` 但未导入 `src/aop` | 在目标包添加 `import _ "github.com/hyperf/hf/src/aop"` |
| `BindWithContext requires first parameter to be context.Context` | `BindWithContext` 命中的目标首参不是 `context.Context` | 调整目标签名或改用 `aop.Bind` |
| `Point.ProceedContext requires first parameter to be context.Context` | 在无 `ctx` 目标上调用了 `p.ProceedContext` | 改用通用的 `p.Proceed()` |
| `last result must be error` | 返回 `error` 的 `Point` 切面或 `Guard` 切入了无 `error` 目标 | 将 `Point` 切面改为无返回值 `func(p aop.Point)`，或给目标补 `error` |
| `constant parameter name` / `constant result index` | `aop.Arg`/`SetArg`/`Result`/`SetResult` 传入了运行期变量 | 改为字符串/整数编译期常量 |
| `use Point directly` / `Point access must be synchronous` | 将 `p` 赋值别名、传给辅助函数或放入 `go func()` 异步使用 | 先用 `aop.Arg`/`Receiver` 取出强类型值再传给辅助函数或 goroutine |
| `option "x" would hide a business parameter` | `.With*` 配置名与目标业务参数重名 | 为切面配置形参换一个不冲突的名字 |
| `no targets for pattern "..."` | `aop.Match` 中的某个模式未命中任何目标 | 检查类型/方法名拼写或移除无效模式 |
| `direct recover in ... would change semantics after weaving` | 目标函数体直接调用了内置 `recover()` | 保留直接调用 recover 的恢复函数，改用其他业务函数作为织入目标 |
| `cannot use woven function as advice` | 把本身被织入的函数又当成切面绑定（防止调用环） | 切面必须是未被织入的普通包级函数 |
