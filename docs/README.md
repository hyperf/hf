# HF 开发手册

第一次使用？先[安装 hf](quick-start/install.md)，再用[同一个服务处理命令和 HTTP 请求](quick-start/overview.md)。示例从空目录创建应用，只需要 Go 和本地回环网络。接入数据库、队列等外部服务时，各章会说明额外条件。

## 快速入门

- [安装与环境要求](quick-start/install.md) · [模块下载范围](quick-start/install.md#模块下载范围)、从源码或固定提交安装、[隔离验证安装和回滚](quick-start/install.md#隔离验证安装和回滚)、迁移模块路径、校验发行包和回退应用
- [变更记录](../CHANGELOG.md) · Beta 适用范围和已知限制
- [创建第一个服务](quick-start/overview.md) · 访问默认首页、调用接口、修改配置和重启
- [目录结构](quick-start/structure.md) · 查看项目指南 `AGENTS.md`，区分业务源码、配置和生成文件
- [命令行](quick-start/cli.md) · [更新、重装和回滚 hf](quick-start/cli.md#更新-hf)、[命令速查](quick-start/cli.md#命令速查)、[多词命令与旧项目升级](quick-start/cli.md#多词命令与旧项目升级)、[从源码查询应用命令](quick-start/cli.md#从源码查询应用命令)、[从源码运行应用](quick-start/cli.md#从源码运行应用)、[开发时自动重启](quick-start/cli.md#开发时自动重启)、[查看部署包帮助](quick-start/cli.md#查看应用帮助)、[查询版本和路由](quick-start/cli.md#部署环境的只读查询)、[查询装配](quick-start/cli.md#查看命令与装配)
- [环境诊断与 JSON 输出](quick-start/cli.md#环境诊断与-json-输出) · 核对实际工具链、工作区和安装来源，在脚本里处理错误
- [生成中间件、请求校验、切面和监听器](quick-start/generators.md) · 将四个入口组合为一个 HTTP 接口
- [AI 编程助手与 HF Skills](quick-start/skills.md) · 项目或全局安装、在线更新、版本固定与回滚
- [应用测试](quick-start/testing.md) · 测试业务逻辑、HTTP 入口和命令

## 核心组件

[单服务支持范围](core/support.md)列出 HTTP、数据访问和队列在失败时的行为与使用限制。

| 开发任务 | 入口 |
| --- | --- |
| 读取配置、按环境覆盖、启动前检查 | [配置与配置提供者](core/config.md) |
| 注册服务、绑定接口、选择实例生命周期 | [依赖注入](core/di.md) · [组件安装、版本检查与配置发布](core/components.md) |
| 评估现有项目的变更 | [预览组件变更](core/components.md#预览组件变更) · [评估应用升级](quick-start/install.md#评估应用升级) |
| 为多个方法添加通用逻辑 | [面向切面编程](core/aop.md) · [编译期切面实战](core/aop.md#为已有方法添加编译期切面) · [完整示例与 API 手册](core/aop-examples.md) · [迁移旧切面](core/aop-migration.md) |
| 在一次请求内传值、并发执行任务 | [上下文与并行任务](core/context.md) |
| 让多个监听器依次处理同一事件 | [事件](core/events.md) |
| 初始化资源、处理启动失败和停机 | [应用生命周期](core/lifecycle.md) |
| 校验业务字段、变换一批数据 | [验证器](core/validation.md) · [集合](core/collection.md) |

## HTTP 服务

- [路由](web/routing.md) · 注册处理函数、路径参数和路由组
- [请求](web/request.md) · 绑定输入、校验和文件上传
- [响应](web/response.md) · 返回正文、JSON、重定向和错误
- [中间件](web/middleware.md) · 控制请求进入处理器的顺序

## 数据访问

- [数据库、游标分页、事务结果与 GTID 切换](data/database.md) · [MySQL 多主机与读写池](data/database.md#配置读写池和建连回退) · [读池内轮换首选端点](data/database.md#在同一读池内轮换首选端点) · [只读回主](data/database.md#只对可重复的查询回主) · [同步任务的连接预算](data/database.md#为同步任务设置连接预算)
- [模型与 ORM、部分保存和事务回滚](data/orm.md)
- [数据库迁移与 MySQL 表结构反向生成](data/migrations.md) · [注册迁移命令](data/migrations.md#注册迁移命令)
- [缓存、失效补偿期间的读取与租约](data/cache.md) · [Redis 重试与连接池](data/cache.md#控制重试与连接池) · [Redis Cluster](data/cache.md#使用-redis-cluster)

## 异步任务与微服务

- [异步队列、事务去重与 RabbitMQ 换主](services/queue.md) · [按键分区](services/queue.md#按键分区处理同步任务) · [同机 Redis 的连接方式](services/queue.md#同机-redis-的连接方式) · [Kafka 与 NATS 换主、NSQ 节点发现](services/brokers.md) · [定时任务](services/scheduler.md)
- [RPC](services/rpc.md) · [服务注册与发现](services/discovery.md) · [分组注册回滚、限流与节点恢复](services/governance.md)

## 运行与部署

- [日志、指标与追踪](services/observability.md) · [Sentry 装配、HTTP 事务、异常诊断、并发投递、日志与指标](services/sentry.md)
- [构建与部署](services/deployment.md) · [覆盖构建](quick-start/cli.md#覆盖构建) · [区分离线查询和部署预检](services/deployment.md#区分离线查询和部署预检)

各章示例默认在独立应用内运行。遇到同名模块、命令或路由时，请换一个新应用，或一起调整示例中的名称和调用地址。
