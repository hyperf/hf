# 依赖注入

[开发手册](../README.md) · [配置](config.md) · [调用上下文](context.md) · [生命周期](lifecycle.md)

应用通过构造函数、字段和入口参数声明依赖。`hf generate` 检查 Go 类型，先排列依赖关系，再生成容器注册代码。启动期共享的对象可以被多个请求同时使用，用户身份、事务等调用级状态应放在[调用作用域](context.md)中。

## 用构造函数注入依赖

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/storage/entry.go`。这里的本地存储依赖一组默认值，读取服务同时使用接口和实现类型。命令会显示两个入口是否取到了同一个对象。

~~~go
package storage

import (
	"context"
	"strconv"
)

type Defaults struct{ Initial string }

func NewDefaults() *Defaults { return &Defaults{Initial: "empty"} }

type Store interface{ Read() string }
type Local struct{ Value string }

func (s *Local) Read() string { return s.Value }

//hyperf:bind Store
func NewLocal(d *Defaults) *Local { return &Local{Value: d.Initial} }

//hyperf:inject
type Reader struct {
	Service  Store  `hf:"inject"`
	Concrete *Local `hf:"inject"`
	Label    string
}

//hyperf:command store shared
func Shared(_ context.Context, _ []string, r *Reader) (string, error) {
	return strconv.FormatBool(r.Service == r.Concrete), nil
}
~~~

在应用根目录 `demo/` 执行。

~~~sh
hf generate .
hf check .
hf explain 'store shared'
go run . store shared
~~~

命令返回 `true`。装配器从 `NewDefaults` 推断出 `*Defaults` 的提供者，随后把它传给 `NewLocal`。`Reader` 的两个字段都引用这一个 `*Local`，未标记的 `Label` 保留空字符串。命令参数中的 `*Reader` 由框架传入。

## 注册工厂和资源

`modules/` 下的包及通过 `//hyperf:component` 显式引入的组件参与装配。导出的 `NewT` 返回同名类型的指针时可以省略声明。其他名称的工厂可以在函数前写 `//hyperf:provide`，例如 `//hyperf:provide 20` 还指定了优先级。工厂可以接收多个依赖，支持以下返回形式。

| 返回形式 | 适用场景 | 资源归属 |
| --- | --- | --- |
| `*T` | 组合现有服务 | 由已有依赖管理各自的资源 |
| `(*T, error)` | 读取并校验配置 | 失败时由工厂处理尚未移交的资源 |
| `(*T, func() error, error)` | 连接、文件、客户端 | 凡返回非空释放函数，容器负责调用，包括本次获取失败的情况 |

例如，再在 `modules/storage/file.go` 中加入一个只在首次访问时打开的文件。把文件路径替换成应用实际使用的路径。

~~~go
package storage

import (
	"context"
	"os"
	"strconv"

	"github.com/hyperf/hf/src/di"
)

//hyperf:provide lazy
func OpenCatalog() (*os.File, func() error, error) {
	f, err := os.Open("config/app.json")
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

//hyperf:command store size
func Size(_ context.Context, _ []string, files *di.Lazy[*os.File]) (string, error) {
	f, err := files.Get()
	if err != nil {
		return "", err
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(info.Size(), 10), nil
}
~~~

重新运行 `hf generate .`，再执行 `go run . store size` 即可查看文件字节数。`files.Get()` 的第一次结果会被缓存，包括构造错误。不要直接关闭共享文件。应用结束时，容器按资源获取的逆序清理。某个释放函数返回错误或发生 `panic(error)` 时，其余释放函数仍会执行，调用方可用 `errors.Is` 查找原始错误。

## 绑定接口和选择实现

- `//hyperf:bind Store` 写在返回具体实现的工厂上。`Store` 应是当前包导出的非泛型、非空接口，也可以是指向此类接口的公开别名。装配器会检查具体类型是否实现了该接口。
- 若需要两个独立的本地状态，把示例中的声明改为 `//hyperf:bind Store separate`，重新生成后运行 `go run . store shared`，输出变为 `false`。启动时会为接口和实现各调用一次工厂，两个实例仍共用 `*Defaults`。若工厂主动返回同一指针，独立缓存仍将指向同一对象。连接池等昂贵资源需要共用时保留默认绑定。
- 已显式绑定的接口优先。未绑定时，装配器从可赋值的候选对象中选择优先级最高的一项，默认优先级为 `0`。最高分相同会报歧义，可以明确绑定接口或调整 `provide` 优先级。同一个具体类型存在多个工厂会报重复绑定。
- 只有精确匹配独立接口键的参数和字段会使用独立实例。即使另一个具名接口拥有相同的方法集，也不会因为这一点自动获得相同的独立键。

## 声明字段注入

若服务只组合已有依赖，将 `//hyperf:inject` 放在导出的非泛型结构体声明上，并给需要注入的字段加上 `hf:"inject"`。装配器生成带字段名的结构体字面量，为容器提供共享的 `*T`。

至少要有一个标记字段。字段须有明确名称且已导出，类型为指针或非空接口。嵌入字段、私有字段、标量、空接口和重复的 `hf` 标签会使生成失败。单独写字段标签不会注册服务。同一个类型再声明 `NewT() *T` 会重复注册。需要构造校验、可选依赖或自定义初始化时，请用显式工厂。

## 选择对象的有效期

| 要求 | 声明或调用 | 获取和释放 |
| --- | --- | --- |
| 整个应用共用 | 普通构造函数或 `//hyperf:provide` | 启动时构造，容器关闭时释放 |
| 首次访问才创建 | `//hyperf:provide lazy` | 注入 `*di.Lazy[T]`，调用 `Get()` |
| 同一请求或任务内共用 | `//hyperf:provide scoped` | 工厂首参为 `context.Context`。注入 `*di.Scoped[T]`，调用 `Get(ctx)`，调用结束时释放 |
| 每次构造新的根对象 | `di.Make[T](app.Container)` | 启动后使用，已有依赖仍共享。若工厂返回受管释放函数，框架立即释放并报告 `di.ErrResourceScope` |

表中的 `T` 是工厂的实际返回类型，例如 `*Request`。HTTP、命令、RPC 和任务处理函数可以直接接收该次调用的 `*Request`。共享服务只能持有其作用域工厂，使用时传入当前调用的上下文。参见[在并行任务中隔离实例](context.md)。

自行托管应用时，可以在 `app, err := wired.Build()` 成功后用 `reader, err := di.Get[*storage.Reader](app.Container)` 取已注册的实例。手动获取要求类型键精确匹配。只通过方法集隐式匹配到的接口可以出现在注入参数中，但要直接按接口从容器获取，需要显式注册该接口键。处理完所有调用后由宿主关闭应用。

## 排查装配问题

`hf explain 'store shared'` 会沿着实际选中的工厂显示字段名、绑定来源和源文件位置。也可以查询完整的包路径加符号名或接口名。`wired/manifest.json` 中的 `construction` 按依赖在前列出声明，独立绑定的工厂只出现一次，`separate` 标志说明其实际缓存方式。

缺少依赖时先检查工厂是否导出、是否参与当前构建以及返回类型是否匹配。出现依赖环时，沿错误中的路径拆分互相依赖的职责。生成失败会保留上一次有效装配，修正声明后重新执行 `hf generate .` 和 `hf check .`。
