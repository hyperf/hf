# 事件与监听器

[开发手册](../README.md) · [依赖注入](di.md) · [异步队列](../services/queue.md)

当业务方法需要通知多个模块时，可以发布一个带类型的事件。监听器依次执行，发布者会等待它们结束。下面通过一个命令观察两个监听器的调用顺序。

## 定义事件

在最小应用中创建 `modules/notice/entry.go`。

~~~go
package notice

import (
    "context"
    "strings"

    "github.com/hyperf/hf/src/event"
    "github.com/hyperf/hf/src/kernel"
)

//hyperf:event
type Created struct {
    Steps []string
}

//hyperf:listen 10
func Notify(_ context.Context, e *Created) error {
    e.Steps = append(e.Steps, "notify")
    return nil
}

//hyperf:listen 50
func Audit(_ context.Context, e *Created) error {
    e.Steps = append(e.Steps, "audit")
    return nil
}

//hyperf:command notice send
func Send(ctx context.Context, _ []string, bus *event.NamedDispatcher) (string, error) {
    e := &Created{}
    if err := kernel.Publish(ctx, bus, e); err != nil {
        return "", err
    }
    return strings.Join(e.Steps, ","), nil
}
~~~

~~~sh
hf generate .
hf describe listeners
go run . notice send
~~~

`hf describe listeners` 列出的 `Created` 事件先匹配优先级 50 的 `Audit`，再匹配优先级 10 的监听器。只想生成一组事件和监听器时，可用 [`hf make listener note`](../quick-start/generators.md)。

`notice send` 输出 `audit,notify`。监听器按优先级从高到低运行，同优先级按注册顺序执行。监听器拿到相同的事件指针，能看到前面监听器写入的内容。需要额外依赖时，在事件参数之后声明即可。

## 失败与中止

- `kernel.Publish` 接受指向具名结构体的非空指针。传入结构体值、空指针或匿名结构体会返回错误。
- 一个监听器返回错误后，发布调用返回该错误，后续监听器不再执行。先前已经写入的文件或发出的请求不会自动撤销。
- 若事件实现 `IsPropagationStopped() bool`，框架会在每个监听器成功返回后检查是否应停止传播。正常中止不产生错误。
- 监听器应使用收到的 `ctx` 执行可取消的 I/O。需要持久化、重试或者跨进程处理时，使用[异步队列](../services/queue.md)，并为有副作用的操作设置幂等键。
