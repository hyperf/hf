# 调用上下文与并行任务

[开发手册](../README.md) · [依赖注入](di.md) · [生命周期](lifecycle.md)

在 HTTP 处理器中使用 `r.Context()`，在命令、RPC 和任务中使用框架传入的 `ctx`。将它继续传给下游调用，可以共享本次调用的元数据、取消信号和依赖。切换到 `context.Background()` 会丢失这些信息。

## 在调用中存取数据

`contextx` 适合保存同一次调用里多个函数要用的临时数据。`di.Scoped[T]` 适合保存需要按调用创建、复用或释放的服务。

| 用法 | 行为 |
| --- | --- |
| `contextx.Set(ctx, key, value)` | 写入当前数据区。没有数据区时返回 `contextx.ErrNoScope` |
| `contextx.Get(ctx, key, fallback)` | 键缺失、值为 `nil` 或没有数据区时返回默认值 |
| `contextx.Has(ctx, key)` | 检查非空值。`false`、`0` 和空字符串均视为存在，带类型的空指针视为不存在 |
| `contextx.Destroy(ctx, key)` | 删除单个键，键不存在时无操作 |
| `contextx.GetOrSet(ctx, key, create)` | 返回已有值，缺失时尝试保存回调生成的非空值 |

`GetOrSet` 的回调在锁外执行。多个调用同时遇到缺失键时，回调可能执行多次，最先成功写入的非空值会供其他调用者复用。回调应当轻量且可以重复执行。若需要只打开一次连接并登记清理函数，应选择作用域工厂。

## 在并行任务中隔离实例

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/report/entry.go`。命令把租户标记传给两个报表任务，每个任务使用独立的缓冲区。即使并发执行，结果仍按提交顺序返回。

~~~go
package report

import (
	"bytes"
	"context"
	"strings"

	"github.com/hyperf/hf/src/contextx"
	"github.com/hyperf/hf/src/di"
	"github.com/hyperf/hf/src/invocation"
)

//hyperf:provide scoped
func NewBuffer(ctx context.Context) (*bytes.Buffer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return new(bytes.Buffer), nil
}

//hyperf:command report build
func Build(ctx context.Context, _ []string, buffers *di.Scoped[*bytes.Buffer]) (string, error) {
	if err := contextx.Set(ctx, "tenant", "demo"); err != nil {
		return "", err
	}
	task := func(name string) func(context.Context) (string, error) {
		return func(child context.Context) (string, error) {
			b, err := buffers.Get(child)
			if err != nil {
				return "", err
			}
			label, err := contextx.GetOrSet(child, "label", func() any {
				return contextx.Get(child, "tenant", "guest").(string) + "/" + name
			})
			if err != nil {
				return "", err
			}
			b.WriteString(label.(string))
			return b.String(), child.Err()
		}
	}
	rows, err := invocation.Parallel(ctx, 2, []string{"tenant"}, task("orders"), task("stock"))
	if err != nil {
		return "", err
	}
	return strings.Join(rows, ", "), nil
}
~~~

在应用根目录 `demo/` 执行。

~~~sh
hf generate .
hf check .
go run . report build
~~~

命令输出 `demo/orders, demo/stock`。将 `[]string{"tenant"}` 改为 `nil` 再运行，两项都会使用 `guest`。任务只能看到明确复制的 `contextx` 键。每个任务写入自己的 `label`，不会覆盖其他任务或父调用的值。

`invocation.Parallel` 的并行上限必须为正数。提交时对选中的键取一次浅拷贝，各任务从这份快照创建独立的数据区和 DI 作用域。父调用的普通 Go 上下文值、调用元数据、截止时间和取消信号继续传递。任务应返回可独立使用的数据，避免把即将释放的资源或指向可变缓冲区的切片交给调用方。

## 共享还是复制

| 操作 | `contextx` 数据 | DI 作用域 |
| --- | --- | --- |
| 直接传递 `ctx` 或使用 `context.WithTimeout` | 共享 | 共享 |
| `contextx.New(parent)` | 空 | 继承 |
| `contextx.Fork(parent, "tenant")` | 只复制指定键，不传键时为空 | 继承 |
| `contextx.Copy(dst, src, keys...)` | 用选定键替换目标数据区，不传键时复制全部 | 保持目标原有作用域 |
| `di.WithScope(parent)` | 继承 | 新建，调用方负责关闭 |
| `invocation.Run` 或 `invocation.Begin` | 空 | 新建 |
| `invocation.Parallel` | 每个任务一份选定键的快照 | 每个任务独立创建和关闭 |

`Copy` 会替换目标原有的全部键。源没有数据区时目标保持不变。`Fork`、`Copy` 和 `Parallel` 都是浅拷贝，指针、映射和切片指向的数据仍可能共享。数据区本身支持并发读写，保存在其中的对象仍需要自行同步。

## 调用边界

`info, ok := invocation.Current(ctx)` 可以读取当前调用的 `Kind` 和 `Name`。名称只标识入口，不能据此判断权限。HTTP 使用请求方法，命令使用命令名，RPC 使用已注册的方法名，队列使用消息名。

每个 HTTP 请求、命令、有效 RPC 方法调用及任务执行尝试进入独立的作用域。HTTP 的接收、处理和结束事件共享该请求的作用域。通过 HTTP 进入 RPC 方法时，方法会拥有独立作用域。任务重试会重新创建作用域。`contextx` 数据和 DI 实例不会通过队列自动传往其他进程。

在已有处理函数里复用依赖时，传递当前上下文即可。在自定义消费者中，可为每条消息使用 `invocation.Run(parent, invocation.Job, name, handle)`，其中 `handle` 接收子上下文并返回结果与错误。需要按协议单独处理关闭结果时，可以用 `invocation.Begin` 取得上下文和作用域，等所有使用者退出后调用 `scope.Close()`。

## 取消与清理

- `invocation.Parallel` 中任一任务失败或清理出错会触发取消。已经开始的任务应检查 `ctx.Err()`，阻塞操作应支持上下文取消。框架等待已启动的任务和清理完成后才返回。失败时结果为 `nil`，任务错误会带上任务下标并合并返回。任务 panic 会被转换为错误。
- `di.Scoped[T].Get(ctx)` 按工厂实例缓存当前作用域内的首次结果，包括构造失败。首次调用的上下文传给构造函数，取消其他等待者只会中断各自的等待。构造其他作用域服务时继续使用工厂收到的 `ctx`，循环等待会返回 `di.ErrScopeCycle`。
- 关闭作用域时先取消上下文，再等待构造完成，最后按获取的逆序释放资源。重复关闭只执行一次。取消上下文本身不会代替手动创建的作用域执行 `Close`，也不会等待应用自行启动的 goroutine。
- `invocation.Run` 合并业务和清理错误，可以用 `errors.Is` 分别判断。业务函数 panic 时会先清理再重新抛出。HTTP 响应可能已经发送，清理失败会记录告警。命令则会把清理错误返回给调用方。
- 从没有作用域的上下文获取服务会得到 `di.ErrNoScope`，关闭后得到 `di.ErrScopeClosed`。`invocation.Current` 仍可能返回已结束调用的元数据，应同时检查上下文及服务获取结果。
