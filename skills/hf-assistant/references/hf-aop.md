# 编译期织入与目标审计

给指定方法加编译期审计？迁移旧的公开包装方法选 [hf-weaving](hf-weaving.md)。

Generate, explain and test HF compile-time AOP bindings and Match exclusions.

## 实施步骤

1. 确认 `go doc github.com/hyperf/hf/aop` 与构建工具匹配。先 `hf aop gen --dry-run --kind around --name Audit ./modules/catalog Reader.ReadOne`，核对写入范围后去掉 --dry-run。先选显式 Bind，批量 `aop.Match("Reader.Read*")` 须检查误命中及排除项，拒绝泛型或变参目标。
2. 用 `hf aop check --json ./modules/catalog` 核对 `compile` 中每条绑定的目标、优先级和 `required`。默认仅提示可选绑定。若项目要求逐条防止漏织入，运行 `hf aop check --strict ./modules/catalog`。注释指令需改成显式绑定才能加 `aop.Require`。
3. 看 `hf aop explain ./modules/catalog Reader.ReadOne` 的优先级与参数、`hf aop preview ./modules/catalog Reader.ReadOne` 的入口、`hf aop usages ./modules/catalog Audit` 的反向引用。每层只委托一次，`aop.Require` 在漏织入时于包初始化触发 panic，单看构建成功无法确认生效。
4. 在可回退副本试 `hf aop sync ./modules/catalog`。注释仅供审查，验证必须走 `hf go test -race -count=1 ./...` 和实际构建。

外部组件能注册入口，并不保证其内部目标可以织入。检查 `dependency_binding`，按最近的 `go.mod` 核对模块归属。把必需目标移入应用模块，或让组件显式调用切面逻辑。保持构建标签与 `CGO_ENABLED` 一致，实际运行构建产物核对业务输出。

`aop.Bind` 是编译期标记，`aspect.Bind` 返回可立即调用的方法。`hf make aspect note` 使用 `//hyperf:weave` 生成公开方法。先按项目已有构建方式选一条路径，再验证实际调用次数。

## 核验

先用 `hf help aop check` 和 `hf help aop gen` 确认目标版本支持相应开关。静态检查仅覆盖当前构建条件选中的本地包。用实际产物测试放行和拒绝路径。

## 场景一 · 审计覆盖

- 前置 业务包有 Reader.ReadOne、ReadAll 和测试计数，均为普通具体方法。
- 操作 在没有其他切面的包中为 ReadOne 生成 Audit，加入计数。用 `hf aop check --strict ./modules/catalog` 检查普通绑定，再用 `aop.Require` 包住绑定并复查。改成批量匹配时保留保护并排除 ReadAll，运行 `hf go test -count=1 ./modules/catalog`。
- 预期 第一次严格检查报告 `optional_binding` 并返回非零，第二次通过。ReadOne 审计一次，ReadAll 零次，业务结果与错误不变。
- 失败与清理 核对 usages 和内部调用点，恢复测试绑定并按 [hf-testing](hf-testing.md) 复测。

## 场景二 · 快照漂移

- 前置 已有两个切面及同步快照，记录非标记区域摘要。
- 操作 改变同一方法两个切面的执行顺序，运行 `hf aop sync --check ./modules/catalog`，再同步和复查。另试对泛型函数生成切面。
- 预期 检查发现过期且不改源码，同步后通过。泛型目标明确失败。
- 失败与清理 只在本次副本用 `hf aop clean ./modules/catalog` 清理标记块，核对非标记内容后恢复。

主线手册 · [编译期 AOP 完整示例与 API 手册（`aop`）](https://github.com/hyperf/hf-docs/blob/main/core/aop-examples.md)
