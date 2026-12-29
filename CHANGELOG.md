# HF 变更记录

## 主线变更（未发布）

以下功能需要使用当前主线源码，未包含在 `v0.1.0-beta.1` 候选包内。

- [MySQL 读池](docs/data/database.md#在同一读池内轮换首选端点)支持在 `read_addrs` 中使用 `round_robin(...)`，让指定读池在新建物理连接时轮换首选端点。同一池内的副本共享连接上限，已有连接继续复用。默认读池和写池仍按配置顺序建连。
- [MySQL 组件](docs/data/database.md#配置读写池和建连回退)关闭所建读写池的驱动日志，防止握手超时等诊断向标准错误泄露端点地址。全局 `mysql.SetLogger` 对这些池不再生效，其他池和返回错误不受影响。
- [`hf build --force`](docs/quick-start/cli.md#覆盖构建)（简写 `-f`）可替换仅含 `app` 和匹配的 `SHA256SUMS` 的旧构建目录。默认仍拒绝覆盖。编译失败时保留旧产物，替换失败时尝试恢复。
- [`hf new`](docs/quick-start/cli.md) 的全部预设新增默认首页 `GET /` 和项目级 `AGENTS.md`。首页返回 `{"method":"GET","message":"Hi, HF."}`。已有项目保持原样。
- [HF Skills](docs/quick-start/skills.md) 支持按项目或当前用户安装、检查、更新、回退和卸载。技能可独立于工具更新，受管文件有本地修改时保留原内容。
- **应用命令有不兼容变更。** [命令名改用空格分词](docs/quick-start/cli.md#多词命令与旧项目升级)，例如 `hf run app info` 和 `./dist/app jobs status ID`。请同步修改旧版冒号声明、帮助、脚本与进程参数，重新生成装配并构建。新增 `hf make command "report daily"`，可用 `hf help --app report daily --dir DIR` 查询。
- [应用二进制](docs/quick-start/cli.md#部署环境的只读查询)增加 `help`、`list`、`version` 和 `--version`，`describe routes` 支持按方法和路径筛选。业务同名命令优先。工具端也支持 `hf -h`、`hf make api --help` 和 `hf version --json`。构建时可通过 `HF_APP_VERSION`、`HF_APP_COMMIT` 写入应用版本和提交号。
- 新增可选的[编译期 AOP](docs/core/aop-examples.md)。使用 `hf go` 测试和运行，使用 `hf build` 发布。原生 Go 构建不会织入这些切面。为保持源码一致，`hf go` 暂不支持 `-overlay`。已有项目可按[迁移指南](docs/core/aop-migration.md)逐个迁移目标。支持结构体注解、批量排除、单值与错误控制、切面模板和可选注释快照。关键绑定可使用 `aop.Require` 在未织入时阻止包初始化。
- [MySQL 组件](docs/data/database.md#配置读写池和建连回退)保留 DSN 显式超时，支持逐项覆盖、多主机建连回退和读写池装配。新增[可选的只读回主示例](docs/data/database.md#只对可重复的查询回主)。
- [组件安装和移除](docs/core/components.md#预览组件变更)新增 `--dry-run`，在临时副本核对依赖、文件、命令和配置。[`hf upgrade --plan`](docs/quick-start/install.md#评估应用升级) 识别框架来源并提示升级注意事项。两种预览支持 JSON，保留原应用。
- [`hf doctor --system`](docs/quick-start/cli.md#环境诊断与-json-输出) 可在项目外检查当前 Go 工具链、工作区和工具来源。`doctor`、`check`、`new`、`build` 支持 `--json`，失败时提供错误码和修复建议。
- [`hf dev`](docs/quick-start/cli.md#开发时自动重启) 在源码或配置变更后重新编译并重启服务。重建失败时保留旧服务。默认只启动 HTTP，可通过 `--with` 选择队列消费者和调度进程。
- [`hf run` 和 `hf serve`](docs/quick-start/cli.md#从源码运行应用) 可在业务子目录执行应用命令或启动 HTTP 服务，保留部署目录和校验文件。
- [主模块压缩包](docs/quick-start/install.md#模块下载范围)排除仓库研发记录，减少安装和更新时的模块下载量及缓存占用。应用依赖和最低 Go 版本保持不变。
- [`hf list --app` 和 `hf help --app`](docs/quick-start/cli.md#从源码查询应用命令) 可从项目子目录或指定目录查询应用命令，无需构建部署包。用 `hf help build`、`hf help make api` 查看工具命令的用法。
- 新增 [`hf list` 和 `hf describe`](docs/quick-start/cli.md#查看命令与装配)、[四个代码生成器](docs/quick-start/generators.md)以及应用的 JSON 帮助和静态路由查询。已注册的同名路由查询命令优先。
- 新建调度项目可使用 [`schedule list`](docs/services/scheduler.md)。应用可[按需注册迁移命令](docs/data/migrations.md#注册迁移命令)，提供只读状态、显式升级和单步回退。
- [`hf build` 生成的应用](docs/quick-start/cli.md#查看应用帮助)支持顶层、`serve` 和业务命令的 `--help` 与 `-h`。原先单独接收帮助参数的命令可用 `app ping -- --help` 显式透传。
- [`hf update`](docs/quick-start/cli.md#更新-hf) 支持检查版本、按主线或正式版更新、指定版本、`--force` 同版本重装和离线回滚。终端显示下载量、编译包数和逐项校验进度，已有应用的依赖与生成代码保持不变。
- 新增 [安装和回滚演练](docs/quick-start/install.md#隔离验证安装和回滚)，可在 Linux 和 macOS 上分别核对本地代理安装、工具自检失败恢复及远端固定版本安装，输出 JSON 报告。
- Go 模块从 `github.com/hyperf/hyperf-go` 迁到 `github.com/hyperf/hf`，命令仍为 `hf`。已有应用需同步更新 import、模块依赖和随附运行时，详见[迁移说明](docs/quick-start/install.md#从旧模块迁移)。
- [Redis 组件](docs/data/cache.md#控制重试与连接池)支持 ACL 用户名、读写超时、池大小和显式关闭命令重试。新增 [Redis Cluster 独立入口](docs/data/cache.md#使用-redis-cluster)，保留单机队列注入和集群重定向。
- [Redis 客户端](docs/data/cache.md#配置-redis)升级到 go-redis v9.17.3，修复反复拒绝连接后已完成的拨号请求在连接池中累积的问题。已有应用需检查其模块依赖并重新构建。
- [队列按键分区](docs/services/queue.md#按键分区处理同步任务)新增可选的 `queue.NewPartitions` 和 `Do`，让使用独立流和驱动的同步任务可以并发处理。补充 Redis 已执行 XACK 但客户端未收到回执时的对账与重放说明。
- [Sentry 发送队列](docs/services/sentry.md#发送队列与过载)在构造和编码事务前检查容量，并为异常预留一个位置。新增可选的有界并发发送和按原因统计丢弃数，默认仍串行投递。优化事务编码和并发连接复用，可将发送并发上限设到 32。
- [Sentry 异常诊断](docs/services/sentry.md#可选的异常诊断)支持按客户端配置脱敏摘要和应用包前缀，用 `sentry.WithStack` 记录业务错误的来源。默认仍以分类名上报。
- 修复 [Sentry HTTP 事务](docs/services/sentry.md#http-事务)缺少请求分类的问题。匹配的路由按模板聚合，记录 HTTP 方法、路由来源和 `http.server` 操作，HTTP 事务不再携带请求编号标签。通用事务保持原有行为。
- [分组注册](docs/services/governance.md)在 Consul 和 Nacos 上校验实例归属，回执丢失时一并核对未确认的注册。部署时需要实例查询权限，已占用的注册键会被拒绝。
- 补充 [Kafka、NATS](docs/services/brokers.md) 和 [RabbitMQ](docs/services/queue.md) 换主时的逐笔对账、重投与迟到确认处理说明。
- [GTID 定位会话](docs/data/database.md)在事务外执行 SQL 前和事务回调前复核位置，避免切主后继续使用失效路由。执行器的公开接口不变，调用方请勿依赖其具体类型。
- [模型缓存](docs/data/cache.md)新增 `WithInvalidations`，待失效的键可绕过 Redis 直接读主库。补充[多 Sentinel 故障转移](docs/services/queue.md)和提交回执丢失后的恢复说明。
- CI 测试矩阵加入 Go 1.28 RC1，主模块和工作区的最低 Go 版本均保持不变。
- 补充[单服务支持范围](docs/core/support.md)，说明上传空间耗尽、中间件重复调用下游和停机超时的处理边界。
- [组件开发](docs/core/components.md)新增固定版本安装、兼容性检查和静态配置发布，支持按装配清单加载组件配置。
- [组件装配](docs/core/components.md)支持按标记递归发现依赖和共享注册。`hf new --with` 新增 `database`、`redis`、`sentry`，队列自动引入 Redis。
- [Sentry](docs/services/sentry.md) 新增按应用装配、结构化日志、计数、瞬时值与分布上报。可选用本地 CPU 剖析并关联请求链路。
- [可观测性](docs/services/observability.md)新增跨队列生产跨度、业务日志关联、异常分类指标和可选的 [Sentry 组件](docs/services/sentry.md)，支持异常、事务、操作轨迹及定时签到。
- [消息中间件](docs/services/brokers.md)新增 Kafka 分区撤销保护、NATS JetStream 通配订阅和队列组，以及 NSQ 多节点消费发现。原有驱动入口保留。
- [异步队列](docs/services/queue.md)新增 MySQL 事务回执、单次重试等待时间、按代次延迟重放，以及可选的 RabbitMQ 原生死信队列。
- [服务治理](docs/services/governance.md)支持 Redis 共享限流、窗口熔断、自定义退避、加权随机、RPC 节点摘除与恢复，以及多服务注册回滚。原有默认策略保持不变。
- [双向游标分页](docs/data/database.md)支持按主键或指定列翻页。排序值相同时按主键升序排列。
- [MySQL 反向迁移](docs/data/migrations.md)可以从已有 InnoDB 表生成建表文件，保留索引并移除当前自增计数。
- [缓存失效补偿](docs/data/cache.md)新增 PostgreSQL 支持。原 MySQL 构造函数继续可用。
- 补充断线恢复测试。提交结果未知时，框架不会自动重放事务。

## v0.1.0-beta.1（私有预发布候选）

本次整理 Alpha 主线已经具备的能力，确定首个 Beta 的试用范围。与最后一个 Alpha 候选提交相比，发行流程增加了独立的 Beta 压缩包、提交信息核对和离线新建应用检查。框架公开 API、应用模板和依赖保持不变。

### 支持范围

- 在 Linux/amd64 上用 Go 1.26.12 或 1.27.0 开发单服务应用。用 `hf` [创建工程](docs/quick-start/overview.md)、生成装配代码和检查依赖。应用可随附运行时，也可固定框架模块版本。
- [依赖注入](docs/core/di.md)采用显式绑定。请求通过上下文传递取消信号，应用支持启动失败回收、停止接收请求和等待在途工作结束。
- [HTTP](docs/web/request.md) 支持单监听器、JSON 和表单校验、上传中断清理。响应写出后发生异常时不会重发状态码。
- [ORM](docs/data/orm.md) 支持保存事件、回读数据库生成值及事务回滚。[缓存](docs/data/cache.md)刷新时会检查并发失效与回填。[队列](docs/services/queue.md)支持 Redis Streams 消费接管和过期确认检查。

### 升级与已知限制

1. 此历史候选使用的模块路径为 `github.com/hyperf/hyperf-go`。升级 CLI 不会更新离线工程里的 `framework/`。按[安装、升级和回退](docs/quick-start/install.md)在副本中验证应用。
2. Go 的严格类型校验与 PHP 有五组已知差异。迁移时逐项核对 JSON、表单输入和错误码。内部直接调用不会自动经过生成的切面包装。
3. MySQL 读位置依赖固定主从拓扑，切主后需要重建路由。同列并发更新可能覆盖，应用应自行处理冲突。
4. Redis 切主验证限于单 Sentinel 且记录已复制的场景。网络分区或异步复制丢失仍可能影响消息。重复投递需要业务侧持久化幂等键。
5. Linux/arm64 和 macOS 的 amd64、arm64 仅提供交叉构建。其他适配器、实验模块和多节点高可用部署不在本次支持承诺内。
