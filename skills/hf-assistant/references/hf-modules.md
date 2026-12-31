# 从业务声明追踪模块装配

把订单逻辑拆成模块与服务？接口注入与实例生命周期选 [hf-di](hf-di.md)。

Split services into HF modules and inspect generated wiring.

## 实施步骤

1. 按业务职责选 `hf make module catalog` 创建单模块或 `hf make service greeting` 建共享执行逻辑与多入口。检查 `modules/` 下的声明与处理器，把纯计算留在普通 Go 包。
2. `hf make` 会更新装配，手改声明后跑 `hf generate .`。用 `hf inspect .` 看整体，以 `hf explain 'service greeting'` 追到构造链。检查 `wired/manifest.json` 与源码是否一致，优先修正声明。

生成前看对应的 `hf help make service` 等帮助。若 `modules/service_billing` 已被占用，支持 `--pkg` 的 CLI 可执行 `hf make service --pkg billingapi billing`。包路径改为 `modules/billingapi`，配置仍是 `services.billing`。先核对命令、路由和任务名是否重复，勿删除原目录。

## 核验

在目标版本运行 `hf help explain`，确认能追踪命令名和方法加路径两种入口。

## 场景一 · 共享服务入口

- 前置 空的 minimal 开发应用。
- 操作 运行 `hf make service greeting`、`hf check .`、`hf explain "POST /services/greeting"`，对比命令路径。
- 预期 两个入口均可定位到业务包，检查它们调用同一执行逻辑，接口验证转 [hf-http](hf-http.md)。
- 失败与清理 若依赖无法解析，回到构造函数参数并撤回错误声明。

## 场景二 · 过期装配

- 前置 已生成 catalog 模块的干净副本。
- 操作 只改业务声明里的命令名，运行 `hf check .`，再 `hf generate .` 并复查。另造重名声明后再生成。
- 预期 过期装配能被发现，合法改名后检查通过，冲突能定位到业务声明。
- 失败与清理 删除测试冲突，恢复原名并重新生成，确认只有预期差异。

## PHP 对照边界

- Go 原生替代 · `hyperf/code-parser`

主线手册 · [目录结构](https://github.com/hyperf/hf-docs/blob/main/quick-start/structure.md)
