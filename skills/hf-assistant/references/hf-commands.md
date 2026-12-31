# 把业务命令交付到应用二进制

增加可从部署包执行的对账命令？更新 hf 工具本身选 [hf-cli](hf-cli.md)。

Register an HF application command with help and explicit argument passthrough.

## 实施步骤

1. 从 `hf make command 'report daily'` 看多词声明 `//hyperf:command report daily` 和处理函数，按业务替换输出、用法与参数检查。对账命令默认先读，真正写入前定义操作 ID 和重跑约束。用 `hf list --app`、`hf help --app report daily --dir .` 静态核对。
2. `hf run report daily hello` 从源码编译执行，`hf report daily` 不会分发到应用。用新版 `hf build .` 交付，检查 `./dist/app list --json`、`./dist/app serve -h` 和 `./dist/app help report daily`。帮助早于 main，包级初始化仍可能运行，避免在 init 连库。

`order show` 与 `order_show` 默认都使用 `modules/command_order_show`。前者已有时，核对 `hf help make command` 支持 `--pkg` 后，用 `hf make command --pkg orderquery order_show`。分别执行两个命令验证分发。仅更换包名不能解决重复的业务命令。

## 核验

在目标版本运行 `hf help make command`，核对命令骨架接受的名称与目录。

## 场景一 · 帮助与字面值

- 前置 minimal 副本，已生成 ping，无旧 dist 和外部依赖。
- 操作 `hf build .` 后运行 `./dist/app ping --help` 及 `./dist/app ping -- --help`。
- 预期 前者打印用法且退出 0，后者执行业务并输出 `ping: --help`。
- 失败与清理 若行为不同，记录构建版本及命令清单，移除临时产物。

## 场景二 · 离线拒绝未知命令

- 前置 仅复制新二进制到无配置的临时目录。
- 操作 运行 `./app serve --help` 和 `./app missing --help`，分别捕获输出、错误和退出码。
- 预期 服务帮助正常且不监听，未知命令写 stderr 并非零退出，不建立数据库连接。
- 失败与清理 检查是否拷贝旧程序和包初始化副作用，清理副本。

## PHP 对照边界

- 部分迁移 · `hyperf/command`

主线手册 · [hf 命令行](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md)
