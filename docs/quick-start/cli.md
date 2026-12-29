# hf 命令行

[开发手册](../README.md) · [安装](install.md) · [目录结构](structure.md)

`hf` 用于创建应用和生成代码。在项目根目录用 `hf make command ping` 创建命令，再用 `hf run ping hello` 执行。应用会输出 `ping: hello`。

## 命令速查

| 想做什么 | 命令 | 运行条件 |
| --- | --- | --- |
| 查开发工具命令 | `hf list`、`hf list --json`、`hf help build`、`hf help make api` | 只需安装 `hf` |
| [管理 AI 编程助手技能](skills.md) | `hf skills install`、`hf skills update`、`hf skills uninstall` | 默认当前项目，`-g` 用于当前用户 |
| [诊断本机环境](#环境诊断与-json-输出) | `hf doctor --system`、`hf doctor --system --json` | 可在项目外执行 |
| [从源码查应用命令](#从源码查询应用命令) | `hf list --app [--json] [DIR]`、`hf help --app COMMAND [SUBCOMMAND ...] [--dir DIR]` | 应用源码、本地 Go 工具链、已就绪的依赖和最新装配 |
| [从源码运行应用](#从源码运行应用) | `hf run COMMAND [ARG...]`、`hf serve [地址]` | 最新装配、本机 Go 工具链和应用所需配置 |
| 带编译期 AOP 运行与测试 | `hf go run`、`hf go test`、`hf go build` | 使用 `src/aop` 或 `//hyperf:before` / `//hyperf:aspect` 的项目 |
| 排查编译期 AOP 绑定与生成入口 | `hf aop explain`、`hf aop usages`、`hf aop preview` | 项目源码与 Go 工具链 |
| 生成切面和同步快照 | `hf aop gen`、`hf aop sync`、`hf aop clean` | 参见[编译期 AOP 手册](../core/aop-examples.md) |
| [监听保存并重启服务](#开发时自动重启) | `hf dev`、`hf dev --with 'jobs run'` | 可写的项目源码、本机 Go 工具链，按需启动 Redis |
| 查部署包有哪些命令 | `./dist/app list [--json]`、`./dist/app --help` | 用新版 `hf build` 构建的二进制 |
| 查部署包中一个命令的用法 | `./dist/app help app info`、`./dist/app app info -h` | 业务命令要已注册。传入字面值见[应用帮助](#查看应用帮助) |
| [核对部署包版本](#部署环境的只读查询) | `./dist/app version [--json]`、`./dist/app --version [--json]` | 版本和提交号由构建方提供 |
| 查处理函数和源码位置 | `hf describe routes`、`hf describe listeners`、`hf describe aspects` | 应用源码、Go 工具链和最新装配 |
| 核对部署包的声明路由 | `./dist/app describe routes --json` | 内置查询只读取编译时记录的方法和路径 |
| 查看应用信息或检查生产依赖 | `./dist/app app info`、`./dist/app app preflight` | 有对应命令的模板，预检需[生产环境配置](../services/deployment.md#使用生产配置) |
| 检查队列及调度 | `./dist/app jobs stats`、`./dist/app schedule list` | 前者需要可靠队列和 Redis，后者需要新版调度模板及有效配置 |
| 核对数据库迁移 | `./dist/app migrate status` | [显式注册](../data/migrations.md#注册迁移命令)后使用，需读取数据库历史表 |

已有项目升级前，先检查[应用命令名和调用方式](#多词命令与旧项目升级)。项目模板里的业务命令和运行时不会随工具升级自动写入旧项目。要在部署包中使用新版内置查询，请用新版 `hf build` 重新构建。

## 更新 hf

在任意目录运行以下命令。第一条只检查版本，第二条更新当前调用的 `hf`，第三条确认结果。

~~~sh
hf update --check
hf update
hf version
~~~

`hf update` 只替换命令行工具。应用的 `go.mod`、`go.sum`、随附的 `framework/` 和生成代码保持原样。要升级应用，先用 [`hf upgrade --plan`](install.md#评估应用升级) 查看依赖来源和本地差异，再单独处理依赖并验证。

| 命令 | 选择规则 |
| --- | --- |
| `hf update --channel main` | 将主线解析为精确版本后安装。Go 伪版本末段是提交号前缀 |
| `hf update --channel stable` | 只选正式版。没有正式版时退出并保留现有工具 |
| `hf update --version VERSION` | 将 `VERSION` 替换为完整模块版本或伪版本，可显式降级。分支名和短提交号不能直接用作版本 |
| `hf update --force` | 即使目标版本和当前版本相同也重新安装。可与 `--version VERSION` 或 `--channel` 一起使用 |
| `hf update --rollback` | 无需 Go 和网络，将当前版本与同目录的 `.hf.previous` 备份交换。仅保留上一份备份 |

通过 `go install` 安装的正式版默认跟随 `stable`，伪版本默认跟随 `main`。Go 的构建信息不保留原分支名，从其他分支或指定提交安装的伪版本也采用这一规则。预发布版、本地源码构建或来源不明时，请显式选择渠道或版本。渠道更新不自动降级。默认情况下，目标版本相同会直接返回成功。

更新时，标准错误依次显示版本解析、下载与编译、文件校验、备份与替换、安装后自检。交互终端有两个进度条，按已完成的工作计数。

- 第 2 步的 `1/2` 表示 HF 模块包已就绪，`2/2` 表示临时安装完成。可见时显示 Go 缓存中 HF 压缩包的大小（MiB）、正在下载的模块和 Go 报告的编译包数。缓存命中时显示 `cached`，编译包数可能为零。直连 Git 或代理未写入缓存时，暂时没有可统计的字节数。
- 第 3 步逐项核对模块与命令路径、模块版本、运行平台和 `hf version` 输出。全部通过后显示 `4/4`，随后才会替换工具。

进度条不估算剩余时间。CI 和重定向输出按步骤各写一行。

需要重装时，`--force` 仍然按选定渠道解析版本并复用 Go 缓存。要保持特定版本，请显式指定 `hf update --version VERSION --force`。它保留权限、降级保护、文件校验和备份，不可与 `--check` 或 `--rollback` 同用。重装成功后，备份会指向重装前的文件。

`--check` 可配合 `--channel` 或 `--version`。在脚本中用 `hf update --check --json` 获取 `current`、`target`、`channel`、`path` 和布尔值 `update_available`。检查成功均返回 0，失败返回非零并将诊断写到标准错误。检查可能更新 Go 模块缓存。

更新需要本机 Go，沿用 Go 的代理和校验设置。工具在临时目录构建并核对模块、版本、平台和 `hf version` 输出。Linux 和 macOS 支持原地更新，要求直接运行名为 `hf` 的可执行文件，文件和安装目录归当前用户所有，其他用户无写权限。安装目录还须可写并支持文件锁、硬链接和原子重命名。遇到符号链接、受管安装或权限问题，请使用原安装渠道，或[在自己的目录安装](install.md#快速安装)。

若替换后自检失败，工具会尝试恢复原文件。若指定的旧版本没有 `update` 命令，可进入更新时显示的安装目录，运行 `./.hf.previous version` 核对备份。确认要覆盖当前工具时，执行 `mv .hf.previous hf` 手动恢复。这会用掉该备份。也可[重新安装](install.md#快速安装)。

## 选择应用骨架

以下命令分别创建一个新目录。项目名后的 Go 模块路径可按你的仓库地址设置。

| 命令 | 初始能力 | 运行条件 |
| --- | --- | --- |
| `hf new --preset minimal hello example.org/hello` | HTTP、配置、健康检查与应用信息 | Go |
| `hf new --with rpc,metrics api example.org/api` | 最小应用加 JSON-RPC 与指标 | Go |
| `hf new --with sentry,database,queue,metrics checkout example.org/checkout` | [内置组件与传递依赖](../core/components.md)，自动引入 Redis | 就绪检查需要 MySQL 和 Redis |
| `hf new --with queue worker example.org/worker` | 最小应用加异步队列 | Redis |
| `hf new --preset service shop example.org/shop` | 商品目录、缓存、队列、定时任务、RPC 与指标 | MySQL 和 Redis |
| `hf new orders example.org/orders` | 默认订单示例 | 默认使用本地文件 |

`--with` 适用于最小应用。`cache` 会引入 `orm`，`schedule` 会引入 `queue`。`database`、`redis`、`sentry` 可单独选择。默认随附本地运行时。若已有可从 Go 模块代理下载的版本，可用 `hf new --require VERSION DIR MODULE` 固定依赖。请使用明确的模块版本号。

## 生成业务代码

在应用根目录执行以下命令。选择需要的生成器即可，避免为同一个入口重复声明命令或路由。

| 命令 | 用途 |
| --- | --- |
| `hf make module catalog` | 新建服务、`GET /catalog` 和 `catalog` 命令 |
| `hf make service greeting` | 给同一业务方法添加 HTTP、RPC、命令和任务入口 |
| `hf component install IMPORT_PATH@VERSION` | 安装指定版本并注册外部组件 |
| `hf component install --dry-run IMPORT_PATH@VERSION` | [预览依赖、文件和命令的变化](../core/components.md#预览组件变更) |
| `hf component remove --dry-run IMPORT_PATH` | 预览取消注册及保留的配置。两种预览均可加 `--json` |
| `hf component check` | 检查当前装配与组件声明的框架版本范围 |
| `hf component publish IMPORT_PATH` | [导出组件配置](../core/components.md)，保留已有文件 |
| `hf make component welcome` | 创建包含配置、接口绑定、作用域和切面的组件 |
| `hf make api users` | 创建 HTTP API |
| `hf make command ping`、`hf make command "report daily"` | 创建单词或多词命令，生成时将完整命令名作为一个参数传入 |
| `hf make middleware note`、`hf make request note` | 创建中间件及请求校验函数，在处理器中显式使用 |
| `hf make listener note`、`hf make aspect note` | 创建事件与监听器、示例服务与切面，见[组合示例](generators.md) |
| `hf make rpc echo` | 注册 RPC 方法 |
| `hf make job notify`、`hf make consumer inbox` | 生成任务与消费入口 |
| `hf make model`、`hf make migration` | 根据表结构生成模型或迁移，见[模型](../data/orm.md)和[迁移](../data/migrations.md) |

`hf make` 会更新装配。手工添加声明后运行 `hf generate .`。可直接修改生成器创建的业务源码。`hf generate .` 维护 `wired/zz_hyperf.gen.go` 和 `wired/manifest.json`。如需单独刷新一个包的 `zz_hyperf_weave.gen.go`，可运行 `hf weave ./modules/orders`，将路径替换为实际使用切面的包。

## 编译期切面的文件操作

以下命令使用[迁移后的 Reader](../core/aop-migration.md)。生成模板默认选择当前包。同步和清理默认选择 `./...`，可传包路径缩小范围。

~~~sh
hf aop gen --kind around --name Audit --dry-run ./modules/catalog Reader.ReadOne
hf aop sync ./modules/catalog
hf aop sync --check ./modules/catalog
hf aop clean ./modules/catalog
~~~

去掉 `--dry-run` 会创建切面源码。`sync` 将预览写入注释，`--check` 只检查是否过期，`clean` 移除注释。编译参数 `--aop-annotate` 紧跟 `hf go build`、`hf go run` 或 `hf go test`，会在构建前同步整个 `./...`。普通构建无需快照。

## 环境诊断与 JSON 输出

在任意目录执行 `hf doctor --system`。它会查询当前目录实际选中的 Go 工具链和工作区，展示正在运行的 `hf` 的位置、构建版本与来源。这个检查无需 HF 项目，也不会装配应用或读取应用配置。

在项目外的空目录中，可以用以下命令连续创建、检查和构建独立应用。

~~~sh
hf doctor --system --json
hf new --json --preset minimal demo
hf check --json demo
hf doctor --json demo
hf build --json demo
~~~

这些命令无需终端。使用 `--json` 时，标准输出只写一个 JSON 对象。进度和诊断使用标准错误，脚本请分开读取两个输出流。成功时退出码为 0，结果包含 `command`、`ok: true` 和 `data`。

| 命令 | `data` 的内容 |
| --- | --- |
| `doctor --system` | `hf_path`、`hf_version`、`hf_module`、`hf_source` 和构建工具用的 `hf_go_version`。当前 Go 启动程序为 `go_path`，实际选中的版本和安装根目录为 `go_version`、`go_root`。两者可能来自不同的工具链。 |
| `new`、`check` | 应用目录 `dir`、声明数 `declarations` 和构造函数数 `constructors` |
| `doctor` | 同 `check`，另含 `hf_version`、框架版本或来源 `framework`、是否检查了配置文件 `profile_checked`。运行环境检查也必须通过。 |
| `build` | 发布目录 `dir` 和 `app` 的 `sha256`，可与同目录的 `SHA256SUMS` 核对 |

系统诊断中的 `workspace` 是有效的 `go.work` 路径、显式关闭的 `off` 或未发现工作区的 `none`。`hf_source` 根据工具的 Go 构建信息区分 `module`、`source`、`replacement` 和 `unknown`，无法据此验证发行签名。报告包含本机路径，分享前可先隐去个人目录。

失败时退出码为 1，`ok` 为 `false`，读取 `error.code`、`error.message` 和 `error.hint`。例如再次执行上面的构建命令，现有 `dist/` 保持不变。

~~~json
{"command":"build","ok":false,"error":{"code":"destination_exists","message":"The destination already exists.","hint":"Choose a new directory or move the previous output aside."}}
~~~

脚本按错误码分支即可。遇到 `stale_assembly` 时在应用目录执行 `hf generate`。`dependency_unavailable` 需检查依赖版本、模块访问权限和本地替换。`go_unavailable`、`go_incompatible` 和 `invalid_workspace` 分别提示检查 Go 安装、版本要求和工作区。`invalid_configuration` 表示应用配置不合法。JSON 模式的诊断不会附带原始编译器输出、代理凭据或配置值。

`hf list --json`、`hf describe` 的 JSON 查询、`hf inspect` 和 `hf update --check --json` 沿用各自的格式。应用命令自行处理参数和输出。

## 查看命令与装配

### 查询工具命令

在任意目录执行 `hf list`、`hf help`、`hf -h` 或 `hf --help` 查看开发工具的命令和用法。以上命令都可加 `--json` 读取工具清单。JSON 对象中的 `commands` 按名称排序，包含 `name`、`usage`。同一命令的多种用法在一个字符串内分行显示。

使用 `hf help make` 或 `hf make -h` 查看这一组生成器，再用 `hf help make api` 或 `hf make api --help` 查看 `hf make api NAME [DIR]` 的用法。执行 `hf build -h` 会显示构建选项。查看帮助不会执行构建或生成代码。`hf run --help` 会把帮助请求交给应用，查询工具的运行命令请用 `hf help run`。

查询本机工具版本可用 `hf version` 或 `hf --version`。加 `--json` 时返回 `application`、`version`、`go_version` 和 `platform`。查看部署包版本请用 [`./dist/app --version`](#部署环境的只读查询)。

### 多词命令与旧项目升级

命令名可以由多个词组成。声明和执行时用空格分词，例如 `//hyperf:command jobs status` 对应 `./dist/app jobs status order-1`，处理函数收到的参数是 `order-1`。分发时优先匹配最长的完整命令名。若同时注册了 `schedule` 和 `schedule list`，执行 `./dist/app schedule list` 会查询调度规则，执行 `./dist/app schedule --once` 会触发单次调度。要把 `list` 作为参数交给较短的业务命令，可以在命令名后加 `--`，前提是该业务命令接受此参数。

下面的命令在最小应用根目录执行。生成器把 `"report daily"` 作为一个名字，在 `modules/command_report_daily` 创建命令。执行时分别传入 `report`、`daily` 两个词。

~~~sh
hf make command "report daily"
hf help --app report daily
hf run report daily hello
~~~

**旧版冒号命令需要手动迁移。** 新版不接受用冒号连接的声明或调用，也不会自动改写已有项目。

1. 将 `//hyperf:command`、`//hf:usage`、`//hf:example` 中的命令名改用空格分词。同步修改手写用法、组件和测试。命令词不能含冒号或以短横线开头，首词 `serve` 保留给 HTTP 服务。
2. 更新启动脚本、容器参数和任务调度配置。例如进程参数数组写成 `["./dist/app", "jobs", "run"]`。在 Go 代码中调用 `app.Call(ctx, "jobs status", id)` 时，完整命令名仍是一个字符串。
3. 执行 `hf generate .`、`hf check .` 并测试应用。用 `hf list --app` 和新构建的 `./dist/app --help` 核对命令。部署时同步切换二进制与启动参数，回退也需成对恢复。

`hf build` 和 `hf run` 可以为旧运行时适配多词命令分发。使用 `go run .` 或直接 `go build` 时，请先[更新应用运行时](install.md#升级和回退)。使用 [`database.MigrationCommand`](../data/migrations.md#注册迁移命令) 时也需升级运行时的数据库包。

### 从源码查询应用命令

在框架仓库外的空目录运行以下命令。先创建应用并生成 `ping`，然后分别从项目外和业务子目录查询。无需先运行 `hf build`。

~~~sh
hf new --preset minimal demo example.org/demo
(cd demo && hf make command ping)
hf list --app --json demo
hf help --app ping demo/modules/command_ping
hf help --app app info --dir demo
(cd demo/modules/command_ping && hf list --app && hf help --app ping)
~~~

两次 `ping` 查询都能看到用法 `ping TEXT` 和示例 `ping hello`。多词命令逐词传入，跨目录查询时用 `--dir DIR` 显式指定项目，例如 `hf help --app --dir demo app info`。单词命令仍可将目录写在名称后。若最后一个词恰好是当前目录下的子目录名，可用 `--dir .` 明确从当前项目查询。命令未声明用法时，帮助显示 `命令名 [ARG...]`。如果业务命令与工具命令同名，加 `--app` 就能查询业务命令，例如 `hf help --app build demo` 适用于注册了 `build` 的应用。

`hf list --app --json` 返回含 `commands` 数组的对象。使用相同版本的 `hf`、相同源码和构建条件时，结果与新构建的 `./dist/app --help --json` 一致。`serve` 在首位，其余命令按名称排序。每项包括 `name`、`usage` 和可选的 `summary`、`example`。当应用声明了与内置查询同名的命令时，清单显示业务定义。

- 两种 `--app` 查询都向上查找最近的 HF 应用。指定 `DIR` 时从该目录开始，否则从当前目录开始。应用可位于模块根目录或其 `src/` 下。遇到无关的嵌套 `go.mod` 会停止查找，此时可显式指定目标应用目录。
- 查询忽略父级 `go.work`，只使用本地 Go 工具链和已有依赖，不会联网下载模块。缺少依赖时，请先按项目要求准备好本地模块或缓存。查询保留 `GOFLAGS` 中的构建标签（如 `-tags=one,two`）和竞态检测等选项。遇到输出文件、编译器包装程序或外部构建缓存等不支持的设置时会报错。
- 查询会校验装配，不运行应用的 `init`、构造函数或业务命令，不访问数据库或 Redis，不改写项目文件或 `dist/`。若装配过期，请在应用根目录运行 `hf generate .`，也可在 `demo` 的父目录执行 `hf generate demo` 后重试。

### 从源码运行应用

沿用上面的 `demo` 和 `ping`。从创建 `demo` 的目录开始，进入业务子目录运行应用。

~~~sh
cd demo/modules/command_ping
hf run app info              # 查看应用信息
hf run ping "hello world"    # ping: hello world
hf run ping --help           # 显示用法
hf run ping -- --help        # ping: --help
hf serve 127.0.0.1:8080
~~~

`hf serve` 等同于 `hf run serve`。未指定地址时使用应用的监听配置。按 Ctrl+C 停止服务。若只想查询，`hf help --app ping` 无需运行应用。`hf run --help` 则会编译并启动应用二进制，Go 的包初始化函数也会运行。

- `hf run` 向上定位应用，在项目外的系统临时目录编译，在应用根目录运行。应用根目录需要可执行的 Go 主包。它和 `hf build` 使用相同的装配检查、嵌入文件检查和内置帮助。已有的 `dist/` 和校验文件保持原样。每次调用都会构建，退出时清理临时目录。装配过期时先在应用根目录执行 `hf generate .`。
- 编译使用本机平台，忽略父级 `go.work`，按 Go 设置解析依赖。构建选项沿用[查询命令](#从源码查询应用命令)的限制。临时目录需位于应用之外且允许执行。请只在可信项目中运行，业务命令可能写文件、连接数据库或处理消息。
- 应用直接接收参数、标准输入和中断信号，保留标准输出、标准错误和退出码。构建失败时诊断写入标准错误。Linux 和 macOS 下，收到中断或终止信号后最多等待 10 秒，再次中断会强制结束。
- 同名命令用 `hf run list` 显式调用。`hf list` 仍查询开发工具。直接输入 `hf ping` 会报错，工具不会把未知命令转给应用。

### 开发时自动重启

在框架仓库外新建一个应用，进入业务子目录运行以下命令。

~~~sh
hf new --preset minimal demo example.org/demo
cd demo/modules/app
HF_HTTP_ADDR=127.0.0.1:8080 hf dev
~~~

看到 `LISTEN 127.0.0.1:8080` 后，在另一个终端执行 `curl http://127.0.0.1:8080/healthz`，应返回 `ok`。修改业务代码或项目的 `config/local.json`，保存后工具会重新装配、编译并重启。按 Ctrl+C 停止整组进程。

- 默认只启动 HTTP 服务。使用可写的开发副本，`hf dev` 会更新生成的装配和切面文件。它在项目外编译并清理临时程序，保留已有 `dist/`。只运行一次可以用 [`hf serve`](#从源码运行应用)。
- 工具按文件内容检查源码、模板、`go.mod`、`go.sum` 和有效配置目录中的 JSON。默认读取应用根目录下的 `config/`，可用 `HF_CONFIG_DIR` 指向其他目录。相对路径从应用根目录解析。环境变量变更需要重新启动工具。
- 每 150 毫秒扫描一次，最后一次变化后等待 300 毫秒再编译。忽略装配输出、`dist/`、`tmp/`、`temp/`、隐藏目录和 `vendor/`。编译期间再次保存时会丢弃旧的编译结果。
- 首次构建失败时退出。重建失败后旧版继续服务，标准错误会显示 `previous application still running`。修复并保存即可重试。新程序编译成功后先停止旧进程，再启动新进程，切换期间可能短暂无法连接。启动失败或某个进程意外退出时会停止整组进程并报错。

已有队列项目可先执行 `hf list --app` 核对命令，准备好独立开发用的 Redis。按[消息的投递入口](../services/queue.md)选择匹配的进程，每次只需运行下列一条。

| 命令 | 随 HTTP 一起启动 |
| --- | --- |
| `hf dev --with 'jobs run'` | 消费 `jobs dispatch` 投递的可靠任务 |
| `hf dev --with 'jobs work'` | 消费 `jobs publish` 投递的普通任务 |
| `hf dev --with schedule,worker` | 按规则投递定时任务并消费示例任务流，包括 HTTP 投递的任务 |

`--with` 接受以上四个命令名，用逗号分隔，每种只能选一次。含空格时用引号包住整个选项值，例如 `hf dev --with 'jobs run,worker'`。工具先验证所选命令都已注册。不会自动执行数据库迁移、重放消息或添加确认参数。队列和调度会产生实际读写，请使用隔离的开发配置。

### 查询路由、监听器和切面

在项目根目录中查询已声明的入口。下列命令按当前 Go 构建条件校验装配，不启动应用，也不执行构造函数。装配过期时先用 `hf generate .` 刷新。可在选项之后传入项目目录。

~~~sh
hf describe routes
hf describe routes --method GET --path /healthz --json
hf describe listeners --json
hf describe aspects --json
~~~

- 路由按路径和方法排序，列出处理函数与相对源码位置。`--method` 忽略大小写，`--path /users` 可匹配 `/users` 和 `/users/{id}`，不会匹配 `/users2`。
- 监听器按匹配到的事件类型展开，再按优先级从高到低排列，同优先级保留注册顺序。
- `hf describe aspects` 仅展示 weave 声明。编译期切面用 `hf aop explain [PACKAGE] TARGET` 查看顺序，用 `hf aop usages [PACKAGE] NAME` 反查切面或注解，用 `hf aop preview [PACKAGE] TARGET` 预览入口。三者默认扫描 `./...`。
- weave 切面按声明顺序列出织入目标和规则，具体方法的最终调用顺序还要核对生成的包装代码。
- 三种查询均支持 `--json`，无匹配时返回空数组。需要查看完整装配或某个入口的依赖链时，用 `hf inspect` 或 `hf explain`。

## 查找问题

| 现象 | 命令 |
| --- | --- |
| 不清楚正在使用哪个版本或依赖来源 | `hf version`、`hf doctor .` |
| 新路由未生效或生成文件有变化 | `hf check .`，再根据提示执行 `hf generate .` |
| 想查命令用到了哪些构造函数 | `hf explain 'service greeting'` |
| 想查路由、任务或配置声明 | `hf explain 'POST /services/greeting'`、`hf explain 'job greeting'`、`hf explain 'options services.greeting'` |
| 工具需要读取全部声明 | `hf inspect .` 输出 JSON |
| 只生成或校验一个包的方法包装 | `hf weave ./modules/catalog`、`hf weave-check ./modules/catalog` |

`hf explain` 将查询表达式作为一个参数读取。任务与命令同名时，`hf explain 'job greeting'` 查询任务处理函数，`hf explain 'command job greeting'` 查询生成消息的命令。

生成报错时先修复诊断中标出的源文件与行号。遇到依赖环时，检查构造函数和注入字段是否互相引用。不要通过直接修改装配文件跳过检查。

## 构建与运行

~~~sh
hf check .
go test ./...
hf build .
./dist/app serve 127.0.0.1:9501
~~~

在应用根目录运行时可读取相对路径下的配置。部署到其他位置时，按[部署说明](../services/deployment.md)配置运行目录、环境和密钥。执行 `hf help` 获取工具命令清单。

## 查看应用帮助

下面的例子在空目录创建一个最小应用，标记构建版本并查看帮助。示例版本和提交号是演示值，正式构建时请替换为实际发布信息。

~~~sh
hf new --preset minimal demo example.org/demo
cd demo
hf make command ping
HF_APP_VERSION=1.2.0 HF_APP_COMMIT=abc1234 hf build .
./dist/app help
./dist/app list
./dist/app help app info
./dist/app app info -h
./dist/app ping --help
./dist/app ping -- --help
~~~

`./dist/app` 是可执行文件的路径，`app info` 是这份应用声明的命令。无参数运行 `./dist/app` 会启动 HTTP 服务，等同于 `./dist/app serve`。查看 `./dist/app serve -h` 可了解监听地址的选择顺序。

- 使用 `help`、`-h` 或 `--help` 查看顶层帮助。使用 `help COMMAND ...`、`COMMAND ... -h` 或 `COMMAND ... --help` 查看指定命令的摘要、用法与示例。若前缀本身没有对应的命令，还可按组查看。例如在最小应用里执行 `./dist/app help app` 会列出 `app info` 和 `app preflight`。帮助写入标准输出，成功退出码为 0。查询未知命令会写入标准错误并返回非零。
- 仅有一个参数 `--help` 或 `-h` 时，应用显示该命令的帮助。要把这个参数本身传给业务命令，在命令名后加 `--`。上例最后一条输出 `ping: --help`。`ping hello --help` 会把两个参数都交给处理函数，仍须满足该命令的参数要求。

### 部署环境的只读查询

沿用上面的应用，直接查询已构建的二进制文件。

~~~sh
./dist/app list --json
./dist/app version --json
./dist/app describe routes
./dist/app describe routes --path /healthz --method GET --json
~~~

- `list [--json]` 列出命令。内置 `list --json`、`help --json`、`-h --json` 和 `--help --json` 都返回含 `commands` 数组的对象。`serve` 排在首位，其余命令按名称排序，元素包含 `name`、`usage` 和可选的 `summary`、`example`。
- `version [--json]` 和 `--version [--json]` 显示应用名、应用版本、提交号、HF 运行时来源与版本、构建用的 HF CLI 版本、Go 版本和目标平台。应用名默认取 Go 模块路径最后一段。构建时通过 `HF_APP_VERSION` 和 `HF_APP_COMMIT` 指定版本和提交号，未提供的值显示为 `unknown`。每项最多 128 个字符，仅支持 ASCII 字母、数字及 `.`、`_`、`+`、`-`。这两项会写入二进制，勿填入密钥或私有配置。查询本机工具版本用 `hf version`。
- `describe routes [--method METHOD] [--path PREFIX] [--json]` 只列出构建时声明的 HTTP 方法和路径，不枚举运行时手工挂载的路由。筛选规则与 [`hf describe routes`](#查询路由监听器和切面) 一致。最小应用默认列出 `GET /healthz`、`GET /readyz`，最后一条命令筛选后返回 `[{"method":"GET","path":"/healthz"}]`。

`version --json` 返回 `application`、`version`、`commit`、`hf_framework`、`hf_cli`、`go_version` 和 `platform`。离线应用使用随附的本地框架时，`hf_framework` 显示 `local`。固定模块版本时可在这里核对实际运行时版本。

应用已注册同名命令时，`help`、`list`、`version`、`describe routes` 让位给业务实现。应用若已声明 `describe`，也会接收 `routes` 参数。此时参数、输出和运行条件由业务决定。可通过 `--help` 和 `--version` 直接使用内置查询。

启用调度的模板还提供[调度清单](../services/scheduler.md)，队列项目支持[按 ID 查询和重放](../services/queue.md)。[迁移命令](../data/migrations.md#注册迁移命令)需在应用中显式注册。

### 编写命令帮助

自定义命令可以在同一个声明注释块里添加下列三行。三项均可省略，每项最多写一次，用法和示例以完整命令名开头。没有用法时显示 `命令名 [ARG...]`。帮助会编入可执行文件，请勿写入密钥或私有配置。

~~~go
//hyperf:command jobs status
//hf:summary 按任务 ID 查询处理状态。
//hf:usage jobs status ID
//hf:example jobs status order-1
~~~

构建不会改写 `main.go`。修改声明后先运行 `hf generate .`。构建前请移走已有的 `dist/`。内置查询在进入 `main` 前返回，无需应用配置、数据库或 Redis，也不会监听端口。Go 的包初始化仍会执行，避免在包级变量或 `init` 中连接外部服务。

若提示 `unknown command "--help"`，请通过 `hf version` 和 `type -a hf` 核对构建工具，再用更新后的工具重新构建。`hf update --force` 会重装解析到的版本。遇到代理延迟时，参照[直连说明](install.md#直接从-github-安装)检查版本。

`hf build`、`hf run` 和 `hf dev` 会编入内置查询。直接 `go build`、`go run .` 以及 `hf go build`、`hf go run` 不会添加这些查询。构建使用临时 Go overlay，项目根目录若有同名的 `000_hf_app_help.go` 或在 `GOFLAGS` 中另设 `-overlay`，构建会报错并保留原文件。
