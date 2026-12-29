# HF

HF 是一个 Go 应用框架，借鉴了 [Hyperf](https://github.com/hyperf/hyperf) 的组件设计，适合构建 Web 服务、微服务和后台任务。你可以从一个 HTTP 接口开始，按需加入数据库、缓存、消息队列和定时任务。

框架通过 Go 类型和显式声明管理依赖。`hf` 命令行工具生成装配代码，让 HTTP、JSON-RPC、命令行和队列任务复用同一份业务逻辑。应用独立编译运行，无需 PHP 或 Swoole。

## 快速安装 `hf`

需要 Go 1.26.0 或更高版本。执行以下命令安装主线工具并检查版本。

~~~sh
go install github.com/hyperf/hf/src/cmd/hf@main
hf version
~~~

如果终端找不到 `hf`，请将 `go env GOBIN` 指向的目录加入 `PATH`。若输出为空，使用 `$(go env GOPATH)/bin`。如果模块代理还未同步，可[直接从 GitHub 安装](docs/quick-start/install.md#直接从-github-安装)。

安装后可用 `hf update --check` 检查新版本，执行 `hf update` 更新命令行工具。已有应用的依赖保持不变。详见[版本选择、重装与回滚](docs/quick-start/cli.md#更新-hf)。

## 快速创建项目

在框架仓库外执行以下命令。示例使用最小预设，无需数据库或 Redis。`demo` 是新建的目录，`example.org/demo` 是应用的 Go 模块路径。

~~~sh
hf new --preset minimal demo example.org/demo
cd demo
hf doctor .
hf list --app
go test ./...
hf build .
./dist/app list
./dist/app version
./dist/app serve 127.0.0.1:9501
~~~

`hf list` 列出工具命令，`hf list --app` 从源码列出应用命令。构建前可在项目子目录用 [`hf help --app app info`](docs/quick-start/cli.md#从源码查询应用命令) 查看用法。部署后用 [`./dist/app list` 和 `./dist/app version`](docs/quick-start/cli.md#部署环境的只读查询) 核对命令和版本。

看到 `LISTEN 127.0.0.1:9501` 后，在另一个终端检查服务。

~~~sh
curl -fsS http://127.0.0.1:9501/healthz
~~~

返回 `ok` 表示服务已启动。在第一个终端按 `Ctrl+C` 停止服务。接下来可参考[快速入门](docs/quick-start/overview.md)添加业务接口。

在应用目录执行 `hf skills install` 安装 [HF 编程助手技能](docs/quick-start/skills.md)。全局安装用 `hf skills install -g`，单独更新技能用 `hf skills update`。

## 版本与迁移

旧项目如有冒号分隔的应用命令，请先按[多词命令升级说明](docs/quick-start/cli.md#多词命令与旧项目升级)更新声明和启动脚本。

当前模块为 `github.com/hyperf/hf`。迁移前的 `v0.1.0-beta.1` 候选使用旧模块路径。需要固定版本或升级已有应用时，请参阅[安装与迁移说明](docs/quick-start/install.md)、[发行页](https://github.com/hyperf/hf/releases)和[变更记录](CHANGELOG.md)。

## 开发文档

| 主题 | 阅读入口 |
| --- | --- |
| 快速上手 | [开发手册](docs/README.md) · [安装](docs/quick-start/install.md) · [快速入门](docs/quick-start/overview.md) · [目录结构](docs/quick-start/structure.md) |
| 命令行 | [命令速查](docs/quick-start/cli.md) · [工具帮助](docs/quick-start/cli.md#查询工具命令) · [应用命令](docs/quick-start/cli.md#从源码查询应用命令) · [代码生成](docs/quick-start/generators.md) |
| 核心组件 | [配置](docs/core/config.md) · [依赖注入](docs/core/di.md) · [切面](docs/core/aop.md) · [上下文](docs/core/context.md) · [事件](docs/core/events.md) · [生命周期](docs/core/lifecycle.md) |
| HTTP 服务 | [路由](docs/web/routing.md) · [请求](docs/web/request.md) · [响应](docs/web/response.md) · [中间件](docs/web/middleware.md) |
| 数据访问 | [数据库](docs/data/database.md) · [迁移](docs/data/migrations.md) · [ORM](docs/data/orm.md) · [缓存](docs/data/cache.md) |
| 任务与微服务 | [异步队列](docs/services/queue.md) · [定时任务](docs/services/scheduler.md) · [RPC](docs/services/rpc.md) · [服务发现](docs/services/discovery.md) |
| 测试与运维 | [测试](docs/quick-start/testing.md) · [可观测性](docs/services/observability.md) · [部署](docs/services/deployment.md) |
