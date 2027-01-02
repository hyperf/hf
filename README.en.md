# HF

[简体中文](README.md) | [繁體中文](README.zh-TW.md) | English

HF is a Go framework for building web services, microservices, and background jobs. Its component design draws on [Hyperf](https://github.com/hyperf/hyperf). Start with a single HTTP endpoint and add a database, a cache, message queues, or scheduled jobs as you need them.

HF uses Go types and explicit declarations to describe dependencies. The `hf` CLI generates the code that wires components together, so HTTP handlers, JSON-RPC services, CLI commands, and queue workers can share the same business logic.

You can build and run your application without PHP or Swoole. If you also run PHP services, Hyperf’s `multiplex.default` protocol lets you [call Go services from PHP](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#php-hyperf-调用-go-服务) and [call PHP services from Go](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#go-调用-php-hyperf-服务).

## Install `hf`

You need Go 1.26.0 or later. Install the CLI from the `main` branch and check its version.

~~~sh
go install github.com/hyperf/hf/cmd/hf@main
hf version
~~~

If your shell can’t find `hf`, add the directory printed by `go env GOBIN` to your `PATH`. If the output is empty, use `$(go env GOPATH)/bin`. If your Go module proxy hasn’t picked up the latest changes, you can [install directly from GitHub](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#直接从-github-安装).

If your project still imports `github.com/hyperf/hf/src/...`, read the [package migration and rollback guide](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#从-src-布局迁移) first. If an update reports a backup from the old CLI entry point, [check `.hf.previous` and save it elsewhere](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#另存旧入口的备份) before retrying.

Run `hf update --check` to check for updates and `hf update` to install one. If you suspect the proxy cache is stale and your network allows direct access, run `hf update --check --channel main --direct` to check the latest commit on `main`.

To reinstall the same version, use `hf update --force` or `hf update -f`. The CLI keeps one backup. Every successful update or reinstall overwrites it. You can [try updating to a specific commit and rolling back offline](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#按提交升级工具并离线回退) on a copy of the CLI first. Updating the CLI leaves your applications and installed skills unchanged.

## Create your first application

Run these commands outside the framework repository. The `hf new` command creates the `demo` directory and sets the Go module path to `example.org/demo`. With the `minimal` preset, you can run the application without a database or Redis.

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

You can [select components](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#选择应用骨架) when you create a project. Run `hf new --with queue-core,schedule-local worker` for a job registry and local scheduling without a Redis server. Choose `cache-store` for a Redis cache or `queue-redis` for Redis Streams.

`hf list` shows the CLI’s own commands. `hf list --app` reads your source code to list application commands. Before you build, try [`hf help --app app info`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) in a project subdirectory to see how to use `app info`. After deployment, run [`./dist/app list` and `./dist/app version`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#部署环境的只读查询) to check the commands and version in the deployed binary.

When the server prints `LISTEN 127.0.0.1:9501`, open another terminal and send a request.

~~~sh
curl -fsS http://127.0.0.1:9501/
~~~

The root endpoint returns this JSON by default.

~~~json
{"method":"GET","message":"Hi, HF."}
~~~

A request to `/healthz` should return `ok`. Press `Ctrl+C` in the first terminal to stop the server. Follow the [quick start](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md) to add your own endpoint.

To rebuild, use [`hf build --force`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#覆盖构建) to replace the existing build once it passes validation. To keep the previous build, move `dist/` elsewhere first.

Use [`hf make service --pkg billingapi billing`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#单独指定生成包名) to choose a Go package name independently of the service name. Use the top-level [`modelcache`](https://github.com/hyperf/hf-docs/blob/main/api/go/cache.md#modelcache) package with a SQL loader or an ORM. On main, use `elasticsearch/projection`, `web/session` and `config/provider`. Update the CLI and runtime together, then regenerate the application wiring. Check the [package migration table](https://github.com/hyperf/hf-docs/blob/main/api/go/README.md#迁移已更名的包) before upgrading.

## AI coding assistant

[hf-assistant](skills/hf-assistant/SKILL.md) helps you develop, debug, and test HF applications using your project’s conventions. It covers [48 topics and 5 offline examples](skills/hf-assistant/references/). For example, try this prompt in Codex.

> `$hf-assistant Add a refund endpoint to the existing orders module and write a test that verifies the transaction rolls back on failure.`

Run `hf skills install` to install the skill in the current application, or add `-g` to install it globally. Check the installed version with `hf skills`. Starting with Skills 1.2.0, `hf-assistant` is the only entry point. If you previously installed `hf-framework`, read the [upgrade and rollback instructions](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#升级与回退) first.

You can also [install with npx](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#使用-npx-安装). Use only one tool to manage skills in each directory.

~~~sh
npx skills add hyperf/hf --skill hf-assistant
~~~

## Versions and migration

If your application uses command names with colons, follow the [migration guide for multiword commands](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#多词命令与旧项目升级) to update your declarations and startup scripts first.

The current module path is `github.com/hyperf/hf`. These examples target main and do not apply to the `v0.1.0-beta.1` candidate. To pin a version or upgrade an existing application, see the [installation and migration guide](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md), [releases](https://github.com/hyperf/hf/releases), and [changelog](CHANGELOG.md).

## Developer documentation

The linked handbook is in Simplified Chinese.

| Topic | Guides |
| --- | --- |
| Getting started | [Developer handbook](https://github.com/hyperf/hf-docs/blob/main/README.md) · [Go API reference](https://github.com/hyperf/hf-docs/tree/main/api/go) · [Installation](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md) · [Quick start](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md) · [Project structure](https://github.com/hyperf/hf-docs/blob/main/quick-start/structure.md) |
| CLI | [Command reference](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md) · [CLI help](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#查询工具命令) · [Application commands](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) · [Code generation](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md) · [Generate PATCH request types](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md#生成-patch-请求) |
| Core components | [Configuration](https://github.com/hyperf/hf-docs/blob/main/core/config.md) · [Dynamic configuration](https://github.com/hyperf/hf-docs/blob/main/core/config.md#动态更新业务配置) · [Dependency injection](https://github.com/hyperf/hf-docs/blob/main/core/di.md) · [Compile-time AOP](https://github.com/hyperf/hf-docs/blob/main/core/aop.md) · [Cross-package rules and entry points](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#102-确定切面的目标模块) · [Test an aspect (`aop/aoptest`)](https://github.com/hyperf/hf-docs/blob/main/api/go/aop.md#aopaoptest) · [Generated aspect wrappers](https://github.com/hyperf/hf-docs/blob/main/core/aspect.md) · [Check aspects and generated wrappers](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#142-hf-aop-check-静态检查与-json-输出) · [Context](https://github.com/hyperf/hf-docs/blob/main/core/context.md) · [Events](https://github.com/hyperf/hf-docs/blob/main/core/events.md) · [Application lifecycle](https://github.com/hyperf/hf-docs/blob/main/core/lifecycle.md) · [Recurring dates, date differences and workdays](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) · [Nullable SQL timestamps](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carboncarbonsql) · [Relative time and localized dates](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbonlocale) |
| HTTP services | [Routing](https://github.com/hyperf/hf-docs/blob/main/web/routing.md) · [Requests](https://github.com/hyperf/hf-docs/blob/main/web/request.md) · [Partial updates with PATCH](https://github.com/hyperf/hf-docs/blob/main/web/request.md#用-patch-区分省略和零值) · [Responses](https://github.com/hyperf/hf-docs/blob/main/web/response.md) · [Middleware](https://github.com/hyperf/hf-docs/blob/main/web/middleware.md) |
| Data access | [Databases](https://github.com/hyperf/hf-docs/blob/main/data/database.md) · [Process batches by primary key](https://github.com/hyperf/hf-docs/blob/main/data/database.md#按主键分批处理) · [Conditional partial updates](https://github.com/hyperf/hf-docs/blob/main/data/database.md#带条件的局部更新) · [Migrations](https://github.com/hyperf/hf-docs/blob/main/data/migrations.md) · [ORM](https://github.com/hyperf/hf-docs/blob/main/data/orm.md) · [Aggregate related records](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#按分类统计商品) · [Caching](https://github.com/hyperf/hf-docs/blob/main/data/cache.md) · [In-process LRU cache](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#进程内-lru-缓存) |
| Jobs and microservices | [Asynchronous queues](https://github.com/hyperf/hf-docs/blob/main/services/queue.md) · [Scheduled jobs](https://github.com/hyperf/hf-docs/blob/main/services/scheduler.md) · [RPC](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md) · [Handle RPC timeouts](https://github.com/hyperf/hf-docs/blob/main/services/governance.md#判断超时后的调用结果) · [Drain application HTTP traffic](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#rpc-服务摘流) · [Drain a standalone HTTP server](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#独立-http-服务摘流) · [Drain sequential TCP requests](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#顺序-tcp-服务摘流) · [Drain a multiplexed server](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#多路复用服务摘流) · [Service discovery](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md) · [Consul HTTP readiness checks](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#consul-http-就绪检查) · [Nacos polling and automatic recovery](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#nacos-轮询与自动恢复) · [Limit how long clients use stale addresses](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#限制旧地址的使用时间) · [Switch nodes on idempotent RPC retries](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#幂等-rpc-重试换址) · [Prefer untried nodes on retries](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#重试优先未尝试的节点) · [Switch nodes with a typed client](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#强类型调用切换节点) |
| Testing and operations | [Run the component examples](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md#运行组件示例) · [Test HTTP requests and commands with `hftest`](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md) · [Identify the failing row in a batch](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#在测试中批量创建商品) · [Verify queue publishing](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#测试队列发布) · [Observability](https://github.com/hyperf/hf-docs/blob/main/services/observability.md) · [Deployment](https://github.com/hyperf/hf-docs/blob/main/services/deployment.md) |
| Message brokers | [Retry notifications with a transactional outbox](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#用事务-outbox-补发通知) · [Bundled RabbitMQ publisher](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#在应用骨架中加入-rabbitmq) · [Publish raw RabbitMQ messages](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#向已有-rabbitmq-交换机发布原始消息) · [Kafka, NATS, and NSQ](https://github.com/hyperf/hf-docs/blob/main/services/brokers.md) |
