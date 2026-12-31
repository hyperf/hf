# 选择接口实现与资源所有权

两个实现如何按接口选一个？并行任务的上下文复制选 [hf-context](hf-context.md)。

Resolve ambiguous HF dependency injection and scope factories.

## 实施步骤

1. 导出 `NewLocal() *Local` 或显式 `//hyperf:provide`，在工厂标 `//hyperf:bind Store` 指定实现。默认接口和具体类型共享实例，`separate` 分别缓存。无绑定时最高优先级并列会歧义。
2. 资源工厂用 `(*T, func() error, error)`，非空清理由容器接管。调用级服务用 `//hyperf:provide scoped` 与 `*di.Scoped[*T]`，仅在调用内 `Get(ctx)`。避免共享实例保存请求状态。
3. 命令、HTTP、RPC 或任务入口直接接收 `T` 时，若共享与按次工厂同时匹配，按 `ambiguous lifetime` 列出的两个位置核对用途。按次实例改用 `*di.Scoped[T]`，共享值可用独立具名类型。提高优先级或改用 Go 别名不能消除冲突。

用 `hf explain` 对照处理函数和入参的模块、工厂及生命周期。Go 类型别名沿用原类型身份。用两次实际调用和清理记录区分共享对象、单次取值和显式句柄。

区分配置合并和服务注册。`provider.Assemble` 接收配置数据，`di.Provider` 注册服务。两者同用时可将配置包导入为 `configprovider`，不要把 PHP 的 `dependencies` 放进启动配置。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/di.Scoped`，核对 Get 接收的上下文类型与首次构造的缓存边界。

## 场景一 · 双实现选择

- 前置 模块中定义 Store 接口及两个可赋值同优先级工厂，命令同时接收 Store 和 *Local。
- 操作 运行 `hf generate .`，再给 Local 工厂加显式绑定并生成，通过命令比较接口与指针。
- 预期 首次歧义，修复后相同。另去掉所有候选或让两工厂循环依赖，生成应失败。
- 失败与清理 按依赖链消除环和重复注册，恢复显式绑定并 `hf check .`。

## 场景二 · 资源不串用

- 前置 作用域工厂按构造与清理次数计数，返回非零大小对象。
- 操作 在两个并发请求内各调两次 `scoped.Get(ctx)`，其中一个提前返回错误，执行 `go test -race ./...`。
- 预期 同请求复用、请求间隔离，结束后清理各一次。
- 失败与清理 记录构造失败路径，等待请求退出，关闭宿主并确认计数归零。

## PHP 对照边界

- 部分迁移 · `hyperf/di`

主线手册 · [依赖注入](https://github.com/hyperf/hf-docs/blob/main/core/di.md)
