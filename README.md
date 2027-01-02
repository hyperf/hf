# HF

简体中文 | [繁體中文](README.zh-TW.md) | [English](README.en.md)

HF 是一个 Go 应用框架，借鉴了 [Hyperf](https://github.com/hyperf/hyperf) 的组件设计，适合构建 Web 服务、微服务和后台任务。你可以从一个 HTTP 接口开始，按需加入数据库、缓存、消息队列和定时任务。

框架通过 Go 类型和显式声明管理依赖。`hf` 命令行工具生成装配代码，让 HTTP、JSON-RPC、命令行和队列任务复用同一份业务逻辑。应用独立编译运行，无需 PHP 或 Swoole。通过 Hyperf 的 `multiplex.default` 协议，可以[从 PHP 调用 Go 服务](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#php-hyperf-调用-go-服务)，也可以[从 Go 调用 PHP 服务](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#go-调用-php-hyperf-服务)。

## 快速安装 `hf`

需要 Go 1.26.0 或更高版本。执行以下命令安装主线工具并检查版本。

~~~sh
go install github.com/hyperf/hf/cmd/hf@main
hf version
~~~

如果终端找不到 `hf`，请将 `go env GOBIN` 指向的目录加入 `PATH`。若输出为空，使用 `$(go env GOPATH)/bin`。如果模块代理还未同步，可[直接从 GitHub 安装](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#直接从-github-安装)。

旧项目如果仍导入 `github.com/hyperf/hf/src/...`，请先阅读[包路径迁移与回退指南](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#从-src-布局迁移)。若更新时提示旧入口备份，请[核对并另存 `.hf.previous`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#另存旧入口的备份) 后重试。

安装后可用 `hf update --check` 检查新版本，执行 `hf update` 更新命令行工具。若怀疑代理缓存滞后且允许直连，可用 `hf update --check --channel main --direct` 复核主线。如需重装相同版本，使用 `hf update --force` 或 `hf update -f`。每次成功替换只保留一个备份，重装也会覆盖上次备份。可先在副本中[按提交升级并离线回退](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#按提交升级工具并离线回退)，已有应用和已安装的 Skills 保持不变。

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

新项目可[按需选择组件](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#选择应用骨架)。用 `hf new --with queue-core,schedule-local worker` 创建带任务注册表和本地调度的应用，无需启动 Redis。只用 Redis 缓存时选 `cache-store`，需要 Redis Streams 时选 `queue-redis`。

`hf list` 列出工具命令，`hf list --app` 从源码列出应用命令。构建前可在项目子目录用 [`hf help --app app info`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) 查看用法。部署后用 [`./dist/app list` 和 `./dist/app version`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#部署环境的只读查询) 核对命令和版本。

看到 `LISTEN 127.0.0.1:9501` 后，在另一个终端检查服务。

~~~sh
curl -fsS http://127.0.0.1:9501/
~~~

默认首页返回以下 JSON。

~~~json
{"method":"GET","message":"Hi, HF."}
~~~

访问 `/healthz` 可检查进程是否正常，预期返回 `ok`。在第一个终端按 `Ctrl+C` 停止服务。接下来可参考[快速入门](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md)添加业务接口。

再次构建时，可用 [`hf build --force`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#覆盖构建) 替换校验通过的旧产物。需要保留旧版本时，请先移走 `dist/`。

需要自定义 Go 包名时，可用 [`hf make service --pkg billingapi billing`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#单独指定生成包名) 保留原服务名。[模型缓存](https://github.com/hyperf/hf-docs/blob/main/api/go/cache.md#modelcache) 使用顶层包 `modelcache`，可以直接加载 SQL 查询结果。主线的模型投影、HTTP 会话和配置装配分别迁到 `elasticsearch/projection`、`web/session` 和 `config/provider`。请配套更新 CLI 和运行时，重新生成装配。升级前请核对[包名迁移表](https://github.com/hyperf/hf-docs/blob/main/api/go/README.md#迁移已更名的包)。

## AI 编程助手

[hf-assistant](skills/hf-assistant/SKILL.md) 按项目约定协助开发、调试和测试 HF 业务应用，提供 [48 个主题和 5 份离线示例](skills/hf-assistant/references/)。例如，在 Codex 中输入 `$hf-assistant 参考现有订单模块，实现退款接口并补充事务回滚测试`。

运行 `hf skills install` 安装到当前应用，全局安装加 `-g`。用 `hf skills` 查看版本。Skills 1.2.0 起只提供新入口，已安装 `hf-framework` 的用户请先阅读[升级与回退说明](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#升级与回退)。

团队也可[使用 npx 安装](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#使用-npx-安装)。同一目录只用一种工具管理。

~~~sh
npx skills add hyperf/hf --skill hf-assistant
~~~

## 版本与迁移

旧项目如有冒号分隔的应用命令，请先按[多词命令升级说明](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#多词命令与旧项目升级)更新声明和启动脚本。

当前模块为 `github.com/hyperf/hf`。本文的主线示例不适用于 `v0.1.0-beta.1` 候选包。需要固定版本或升级已有应用时，请参阅[安装与迁移说明](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md)、[发行页](https://github.com/hyperf/hf/releases)和[变更记录](CHANGELOG.md)。

## 开发文档

| 主题 | 阅读入口 |
| --- | --- |
| 快速上手 | [开发手册](https://github.com/hyperf/hf-docs/blob/main/README.md) · [Go API 参考手册](https://github.com/hyperf/hf-docs/tree/main/api/go) · [安装](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md) · [快速入门](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md) · [目录结构](https://github.com/hyperf/hf-docs/blob/main/quick-start/structure.md) |
| 命令行 | [命令速查](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md) · [工具帮助](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#查询工具命令) · [应用命令](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) · [代码生成](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md) · [生成 PATCH 请求](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md#生成-patch-请求) |
| 核心组件 | [配置](https://github.com/hyperf/hf-docs/blob/main/core/config.md) · [动态配置](https://github.com/hyperf/hf-docs/blob/main/core/config.md#动态更新业务配置) · [依赖注入](https://github.com/hyperf/hf-docs/blob/main/core/di.md) · [编译期 AOP](https://github.com/hyperf/hf-docs/blob/main/core/aop.md) · [跨包规则与入口限制](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#102-确定切面的目标模块) · [切面单测 (`aop/aoptest`)](https://github.com/hyperf/hf-docs/blob/main/api/go/aop.md#aopaoptest) · [切面包装生成](https://github.com/hyperf/hf-docs/blob/main/core/aspect.md) · [检查切面与包装文件](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#142-hf-aop-check-静态检查与-json-输出) · [上下文](https://github.com/hyperf/hf-docs/blob/main/core/context.md) · [事件](https://github.com/hyperf/hf-docs/blob/main/core/events.md) · [生命周期](https://github.com/hyperf/hf-docs/blob/main/core/lifecycle.md) · [账期遍历、日期差与工作日](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) · [可空 SQL 时间](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carboncarbonsql) · [相对时间与本地化日期](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbonlocale) |
| HTTP 服务 | [路由](https://github.com/hyperf/hf-docs/blob/main/web/routing.md) · [请求](https://github.com/hyperf/hf-docs/blob/main/web/request.md) · [PATCH 部分更新](https://github.com/hyperf/hf-docs/blob/main/web/request.md#用-patch-区分省略和零值) · [响应](https://github.com/hyperf/hf-docs/blob/main/web/response.md) · [中间件](https://github.com/hyperf/hf-docs/blob/main/web/middleware.md) |
| 数据访问 | [数据库](https://github.com/hyperf/hf-docs/blob/main/data/database.md) · [按主键分批处理](https://github.com/hyperf/hf-docs/blob/main/data/database.md#按主键分批处理) · [带条件的局部更新](https://github.com/hyperf/hf-docs/blob/main/data/database.md#带条件的局部更新) · [迁移](https://github.com/hyperf/hf-docs/blob/main/data/migrations.md) · [ORM](https://github.com/hyperf/hf-docs/blob/main/data/orm.md) · [关联统计](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#按分类统计商品) · [缓存](https://github.com/hyperf/hf-docs/blob/main/data/cache.md) · [进程内 LRU 缓存](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#进程内-lru-缓存) |
| 任务与微服务 | [异步队列](https://github.com/hyperf/hf-docs/blob/main/services/queue.md) · [定时任务](https://github.com/hyperf/hf-docs/blob/main/services/scheduler.md) · [RPC](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md) · [RPC 超时后的处理](https://github.com/hyperf/hf-docs/blob/main/services/governance.md#判断超时后的调用结果) · [应用 HTTP 摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#rpc-服务摘流) · [独立 HTTP 摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#独立-http-服务摘流) · [顺序 TCP 摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#顺序-tcp-服务摘流) · [多路复用服务摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#多路复用服务摘流) · [服务发现](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md) · [Consul HTTP 就绪检查](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#consul-http-就绪检查) · [Nacos 轮询与自动恢复](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#nacos-轮询与自动恢复) · [限制旧地址的使用时间](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#限制旧地址的使用时间) · [幂等 RPC 重试换址](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#幂等-rpc-重试换址) · [重试优先未尝试的节点](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#重试优先未尝试的节点) · [强类型调用切换节点](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#强类型调用切换节点) |
| 测试与运维 | [运行组件示例](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md#运行组件示例) · [用 `hftest` 验证 HTTP 和命令](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md) · [定位批次失败行](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#在测试中批量创建商品) · [核对队列发布](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#测试队列发布) · [可观测性](https://github.com/hyperf/hf-docs/blob/main/services/observability.md) · [部署](https://github.com/hyperf/hf-docs/blob/main/services/deployment.md) |
| 消息代理 | [用事务 Outbox 补发通知](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#用事务-outbox-补发通知) · [随附 RabbitMQ 发布器](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#在应用骨架中加入-rabbitmq) · [RabbitMQ 原始消息发布](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#向已有-rabbitmq-交换机发布原始消息) · [Kafka、NATS 与 NSQ](https://github.com/hyperf/hf-docs/blob/main/services/brokers.md) |
