# HF 变更记录

## 主线变更（未发布）

以下功能需要使用当前主线源码，未包含在 `v0.1.0-beta.1` 候选包内。

- **编译期 AOP 破坏性变更**　将 `.hf/aop/<import-path>/bind.go` 中的规则迁入构建入口会导入的应用包，再移走旧文件。使用 `aop.Weave` 直接绑定导出函数或方法，按名称匹配时用 `aop.Match(...).In(pkgPath)`，可与 `Exclude` 按任意顺序连用。声明包中的 `aop.Require` 也能在原生 Go 构建的程序启动时阻止漏织入。跨包规则支持导出具名基础类型常量（如 `time.Duration`）与嵌套/重导出类型别名，提升方法报错直接给出声明接收者或 `aop.Match(...).In(...)` 提示。同步升级 CLI 与运行时，按[跨包织入说明](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#102-确定切面的目标模块)验证各个构建入口。HF Skills 1.2.70 同步更新。
- 修复独立组件跨包 `Require` 漏检、精确泛型实例因嵌入别名而错织及重导出类型别名引入的多余导入环。无法保留嵌入字段名或可能在目标包 `init()` 前读取状态时，按原声明位置报错。
- `hf aop check` 指定单个 `main` 包时只检查该入口可达的绑定。多个入口对共享包的跨包规则不一致时，请分别构建或测试。修复跨包注解提供者的覆盖率路径和更换工作目录后 `-trimpath` 产物不一致的问题。
- 移除公开包 `aop/runtime`（内部实现迁至 `aop/internal/runtime`）。业务代码统一使用 `aop.Point`、`aop.Meta` 和 `aop.UnhandledError`，切面单测使用 `aop/aoptest` 的 `Run`。依赖反射的项目请更新这三个类型的包路径。修复 `-coverpkg` 与 `importmap` 下的编译期桥接注入。
- 修复包路径以 `.go` 结尾时的编译与查询、跨包泛型别名及纯测试包外部测试绑定的处理。在 HF 仓库运行 `make test-aop-clients`，可对照十五个第三方库及 `gorm/gen` 生成代码的原生与织入行为。
- [etcd 前缀映射](https://github.com/hyperf/hf-docs/blob/main/core/config.md#从-etcd-前缀更新业务配置) 补充用 `SourceFunc` 处理可选键删除和无关写入的示例。`Etcd.Prefix` 现在拒绝超过 1000 行、含重复键或声明条数与实际不符的响应。HF Skills 1.2.68 同步更新。
- [Apollo 单命名空间长轮询](https://github.com/hyperf/hf-docs/blob/main/core/config.md#等待-apollo-配置变更) 可用 `Center.RunApollo` 管理。配置被接受或确认未变后才推进通知游标，本地回退期间暂停追踪。HF Skills 1.2.67 同步更新。
- [多份配置一起生效](https://github.com/hyperf/hf-docs/blob/main/core/config.md#一起应用多份-json-配置) 新增 `configcenter.GroupJSON` 和 `JSONPart`，支持把 Nacos 多个 Data ID 或 Apollo 多个命名空间按别名组合。任一项读取失败时保留整份旧配置。HF Skills 1.2.66 同步更新。
- [动态配置](https://github.com/hyperf/hf-docs/blob/main/core/config.md#动态更新业务配置) 补充整棵替换业务配置的示例。无条件读取收到 HTTP 304 时返回 `configcenter.ErrInvalid`，恢复失败会保留固定版本。Apollo 条件读取和长轮询继续支持 304。HF Skills 1.2.65 同步更新。
- [Carbon 本地化展示](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbonlocale) 新增可选的 `locale.Formatter`。按请求指定时钟、地区、语言和“刚刚”阈值，支持中英文相对时间和常用日期模板。HF Skills 1.2.64 同步更新。
- [Carbon 可空时间](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carboncarbonsql) 新增可选的 `carbonsql.NullTime`，区分 SQL NULL 与有效时间，按 UTC 微秒读写。保留 `carbon.Time` 原有的 JSON 和 SQL 参数行为。HF Skills 1.2.63 同步更新。
- [Carbon 日期序列](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) 新增日历间隔与按需遍历，支持按首期定位或逐期累加，可反向遍历、排除端点、过滤和限制输出。HF Skills 1.2.62 同步更新。
- [Carbon 日期差与工作日](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) 支持按起点地区计算日历日差和完整账月，按工作日加减和统计。默认排除周末，允许自定义假期、补班及扫描上限。HF Skills 1.2.61 同步更新。
- [Carbon 日历区间](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) 新增可注入的地区时钟、日周月季年查询范围、日期判断与常用格式。区间包含起点，排除下一周期开头。HF Skills 1.2.60 同步更新。
- [Carbon 日期与账期](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) 新增 RFC 3339 解析、指定地区解析和安全构造。按周、月、年加减时保留地区，月末可选进位或截到当月最后一天。原有 UTC 微秒 JSON 和零值规则不变。HF Skills 1.2.59 同步更新。
- 新建项目时可[单独选择](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#选择应用骨架) Redis 缓存（`cache-store`）、任务注册表（`queue-core`）、Redis Streams（`queue-redis`）和本地调度（`schedule-local`）。保留原有预设与组合。框架商店示例中的商品和订单从 `modules/shopresources` 共享数据库与 Redis 客户端。单独复制业务模块时请一并保留这个资源模块。HF Skills 1.2.58 同步更新。
- 修复同一文件末尾的带类型 `aop.Require` 可能让其他绑定在初始化时 panic 的问题。`hf go test` 按实际测试依赖处理覆盖率和显式文件。编译器会检查跨包延迟调用、泛型实例和生效的注解监听器。请将已织入的同包辅助函数改为接收普通值。为 `Remember` 或内部 `fill` 织入切面后，加载函数也不能捕获 `Point`。详见[使用限制](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#132-完整限制清单)。HF Skills 1.2.57 同步更新。
- **破坏性变更**　`hf upgrade --plan` 及组件预览只识别 `github.com/hyperf/hf`，JSON 不再返回 `data.framework.legacy`。织入文件头改用 `hf weaving`。升级后若提示无法识别已有包装，请[核对并备份后重新生成](https://github.com/hyperf/hf-docs/blob/main/core/aspect.md#升级后重新生成包装文件)。Sentry 客户端标识更新为 `hf/1`。HF Skills 1.2.56 同步更新。
- **编译期 AOP 破坏性变更**　用 [`aop.Weave`、`aop.WithAspect` 与 `aop.Require(rules...)`](https://github.com/hyperf/hf-docs/blob/main/core/aop.md) 统一声明切面与注解。所有切面统一实现 `Process(ctx, p)`，支持串行重试、泛型函数/方法实例、跨包 `OnAnnotation` 监听、快路径 0 分配与按层自动降档及 `.hf/aop` 外部包织入。升级时同步更新 HF CLI 与运行时，`aop.SetResult(p, index, value)` 保留下标在前的顺序，写首项用 `aop.SetValue(p, value)`，两者均无返回值。模块与显式工作区的绑定目录冲突时拒绝构建，外部绑定只织入应用指定的规则。旧指令和无法确认同步执行的 `Point` 闭包会在编译期报错。详见[迁移指南](https://github.com/hyperf/hf-docs/blob/main/core/aop-migration.md)。旧运行时与新 CLI 混用时会提示迁移绑定。跨包延迟调用在增量构建时重新校验，cgo 和覆盖率构建按原始模块区分依赖。HF Skills 1.2.54 同步更新。
- **破坏性变更**　[模型缓存](https://github.com/hyperf/hf-docs/blob/main/api/go/cache.md#modelcache) 使用顶层包 `github.com/hyperf/hf/modelcache`，可独立于 ORM 使用。曾导入 `orm/modelcache` 的应用请更新路径。移除 `Model.AfterCommit` 方法，使用 ORM 时请在 `orm.Options.AfterCommit` 回调中按主键调用 `memo.Forget` 并返回错误。持久化失效队列、缓存键和表结构不变。
- 测试夹具已移到使用它们的包和应用检查目录。AOP 基准改用 `python3 -B .github/checks/application/bench-aop.py --check-allocs`，订单互通建表脚本位于 `interop/orderstore/testdata/schema.sql`。
- PHP 互通环境改用 `bash php/runtime/setup.sh` 安装。Snowflake 对照材料随包存放在 `snowflake/testdata/`。主线已移除历史归档，可按 [恢复早期验证材料](AGENTS.md#恢复早期验证材料) 从固定提交复原。
- **破坏性变更**　Elasticsearch 模型投影从 `scout` 迁到 `elasticsearch/projection`，改用 `projection.Projector`。原索引、外部版本及删除标记不变。HTTP 会话改用完整模块的 `web/session`，Cookie 和 Redis 数据格式不变。配置装配改用 `config/provider`，请配套升级 CLI 与运行时，再执行 `hf generate`。HF Skills 1.2.49 同步更新。
- **破坏性变更**　事务、保存点和提交回调统一使用 [database/transaction](https://github.com/hyperf/hf-docs/blob/main/data/database.md#选择事务包与驱动)，由应用选择驱动。完整模块的订单示例改用 `interop/orderstore` 和 `interop/orderqueue`。旧 `data`、`data/transaction`、`async` 已移除，使用反射的应用需核对类型声明路径。单进程缓存从 `cache.NewLocal`、`*cache.Local` 迁到 `cache/lru` 的 `lru.New`、`*lru.Cache`。HF Skills 1.2.48 同步更新。
- **破坏性变更**　[八个包已更名](https://github.com/hyperf/hf-docs/blob/main/api/go/README.md#迁移已更名的包)，旧路径已删除。`application` 改为 `httpserver`，`swagger` 改为 `openapi`，`memory` 改为 `counter`，`serializer` 改为 `codec/json`，`viewengine` 改为 `view/blade`，`protocol` 改为 `rpc/wire`，`queue/reliable` 改为 `queue/redisjob`，`macroable` 改为 `macro`。升级时同步修改导入、调用和反射路径，重新生成装配。将 `viewengine.Blade` 改为 `blade.New`。与标准库并用时用 `hfjson.Decode[T]`。Redis 作业和 RPC 帧的存储与传输格式未变。HF Skills 1.2.47 同步更新。
- 生成业务模块时可用 [`--pkg`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#单独指定生成包名) 单独选择 Go 包名，避免多词命令与带下划线的命令占用同一目录。不指定时沿用默认路径。新增 [`poolguard/mysqlsession`](https://github.com/hyperf/hf-docs/blob/main/api/go/database.md#poolguardmysqlsession)，由应用自行选择 MySQL 驱动。
- HTTP JSON-RPC 在总期限到达后放弃迟到的回包，避免将它当作节点或服务恢复的依据。治理策略的退避也受剩余时间约束。写请求请先[核对实际结果](https://github.com/hyperf/hf-docs/blob/main/services/governance.md#判断超时后的调用结果)。HF Skills 1.2.42 同步更新。
- Outbox 可用 [ReplayAt](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#按审批代次重放-outbox-任务) 核对审批代次，旧 Replay 仍按 ID 操作。 HF Skills 1.2.41 同步更新。
- 框架源码的[竞态检查](https://github.com/hyperf/hf-docs/blob/main/core/support.md#核对框架源码的竞态检查结果)分别核对顶层用例和必跑子例的真实执行结果，缺失、跳过、构建失败与业务失败分开记录。离线检查也会对照当前源码中的注解装配位置。 HF Skills 1.2.40 同步更新。
- 内置事件分发器支持[按需构造事件](https://github.com/hyperf/hf-docs/blob/main/core/events.md#按需构造事件)。没有响应监听器时跳过正文副本，保留各阶段的快照隔离、首次分发冻结和第三方总线行为。 HF Skills 1.2.38 同步更新。
- HTTP 异常处理完成后，按最终响应和原始原因分别[核对告警与操作失败](https://github.com/hyperf/hf-docs/blob/main/services/observability.md#核对-http-告警与失败数)。普通业务 4xx 不再作为服务端故障上报，超时单列，响应监听失败日志不再输出原始错误。 HF Skills 1.2.37 同步更新。
- 单实例和组注册可显式选择相同的[回执丢失处理策略](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#核对丢失的注册回执)。按归属回收时只清理匹配的标记，回读失败可重试。心跳停止时保留与取消同时出现的错误。 HF Skills 1.2.36 同步更新。
- 字符串任务可在独占的 Redis 7 以上票据流启用[结果保留和票据回收](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#字符串任务的可选保留策略)。投递与结果检查可在一条脚本内完成，退出时保留消费者清理错误。旧入口沿用原保留策略。 HF Skills 1.2.35 同步更新。
- ORM 在一次写入中只解析一次主键，确认插入一行后才发出创建事件，启用回调的创建和全量更新按库中实际值生成[事件快照](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#区分已写入和已提交)。已有模型缓存补偿表可单独[追加和回退补偿键索引](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#为补偿键增加索引)。 HF Skills 1.2.34 同步更新。
- HTTP、命令、RPC 和任务入口共用已解析的装配信息。可以在[组件预览](https://github.com/hyperf/hf-docs/blob/main/core/components.md#预览组件变更)和[入口解释](https://github.com/hyperf/hf-docs/blob/main/core/di.md#核对入口依赖)核对工厂、生命周期、模块来源与类型别名。目标队列保留的任务名称在生成前报错。 HF Skills 1.2.33 同步更新。
- 追踪任务使用保留前缀 `hf.trace.v1.`。强类型任务拒绝误投的追踪信封，避免写入空业务字段。按[任务追踪升级与回退](https://github.com/hyperf/hf-docs/blob/main/services/observability.md#升级和回退任务追踪)核对历史积压、保留的 JSON 形状及键长，先升消费者。 HF Skills 1.2.32 同步更新。
- 新建项目按所选组件装配客户端。随附与[固定模块](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#核对固定模块的客户端配置)配置一致，旧版缺少所需组件时明确报错。诊断、开发、预览和构建统一识别[配置与密钥目录](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#核对应用使用的配置目录)，相对配置路径从项目根解析。 HF Skills 1.2.31 同步更新。
- 恢复 `rabbit.Driver` 的 Go 可比较性。复制的句柄共享连接与关闭状态。请继续通过构造函数创建驱动，按[消息发布与连接管理](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#识别发布结果未知)处理确认结果。
- 装配、切面诊断与构建按活动文件和应用模块判断[组件切面](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#102-确定切面的目标模块)。依赖内无法织入的必需目标会提前报错，可选绑定给出诊断。本地目标仍可调用外部切面。生成时请与构建保持相同的标签及 cgo 选项。 HF Skills 1.2.30 同步更新。
- RabbitMQ 和 NSQ 发布时限覆盖排队、握手、发送和确认。写入后失去确认可用 `errors.Is(err, queue.ErrPublishUnknown)` 识别。请先[核实投递结果](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#识别发布结果未知)。RabbitMQ 收发分离，NSQ 单连接串行发布，不自动重发。 HF Skills 1.2.29 同步更新。
- HTTP JSON-RPC 在选址失败、请求过大或地址无效时保留[半开探测](https://github.com/hyperf/hf-docs/blob/main/services/governance.md#判断半开探测是否有效)状态。选址函数返回的 503 不会触发自动重试，显式 `CountsFailure` 仍能检查原始错误。 HF Skills 1.2.28 同步更新。
- 可靠队列嵌套 `Worker.Handle` 时，由外层统一管理尝试、退避和死信。资源释放错误单独记录，不再把暂时失败误判为永久失败。自定义驱动用 `queue.IsPermanent` 判断业务结果。升级时请核对[重试与死信的归属](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#谁决定重试和死信)。 HF Skills 1.2.27 同步更新。
- 新生成的入口在装配前接管退出信号，启动取消后等待回滚最多 10 秒，第二次信号强制退出。[旧入口迁移](https://github.com/hyperf/hf-docs/blob/main/core/lifecycle.md#迁移已有入口)需手动合并 `main.go`。受管 HTTP 服务默认读取 30 秒、写入 60 秒、空闲 90 秒，支持[分别配置或关闭](https://github.com/hyperf/hf-docs/blob/main/core/config.md#设置受管-http-时限)。自建服务调用 `httpserver.Serve` 时只设置 5 秒请求头时限。HF Skills 1.2.26 同步更新。
- [按次依赖](https://github.com/hyperf/hf-docs/blob/main/core/di.md#区分共享与按次实例)与共享工厂同时匹配调用入口时，生成器会指出两个来源。需要按次实例的入口可显式使用 `*di.Scoped[T]`。应用总线在构造和绑定时拒绝提前发布，避免声明的监听器静默失效。请将发布移到 [Boot 或 Start](https://github.com/hyperf/hf-docs/blob/main/core/events.md#选择首次发布的时机)。HF Skills 1.2.25 同步更新。
- 修复[事务失效后仍能写入](https://github.com/hyperf/hf-docs/blob/main/data/database.md#区分局部回滚与事务失效)的问题。保存点管理失败或检测到数据库已回滚整笔事务时，`data.Scope` 会拒绝后续读写和嵌套操作，避免写入被自动提交。局部回滚成功后仍可处理预期冲突。HF Skills 1.2.24 同步更新事务、模型和 Outbox 指引。
- 新增[可运行的组件示例](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md#运行组件示例)，对照缓存调用与切面，验证队列投递、事务回执、路由与 RPC 治理、跨时区调度及 OpenAPI 文档。
- [`hf aop check`](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#142-hf-aop-check-静态检查与-json-输出) 同时检查生成的方法包装和编译期切面，定位缺失、过期或残留的包装文件。默认提示未受 `aop.Require` 保护的绑定，`--strict` 将这些提示升级为错误。支持 `--json`，不改写项目文件。完整模块提供 `weaving.Inspect` 供工具读取包装状态与匹配顺序。修复了单独使用 `aop.Tag` 时分析器越界的问题。HF Skills 1.2.22 更新了切面检查与迁移示例。
- 选择数据库组件的离线项目随附 [事务 Outbox](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#用事务-outbox-补发通知) 包和 MySQL 建表语句。应用通过迁移建表，按需运行中继和消费者。HF Skills 1.2.21 同步更新事务、队列和故障恢复指引。
- [关联统计](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#按分类统计商品) 新增 `orm.WithCount` 和 `orm.WithExists`。按外键批量查询关联数量或是否存在，沿用模型的软删除设置。HF Skills 1.2.20 更新 ORM 与数据库指引。
- [按主键分批处理](https://github.com/hyperf/hf-docs/blob/main/data/database.md#按主键分批处理) 新增 `Repository.ChunkByID`。回调前保存末行主键，处理时可删除已处理的行，支持提前结束与取消。HF Skills 1.2.19 更新数据库指引。
- [`hf make request --patch NAME [DIR]`](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md#生成-patch-请求) 可生成带 `web.Optional` 字段的请求校验函数，区分省略、零值与显式清空。普通请求模板保持不变。HF Skills 1.2.18 同步更新 HTTP 与校验指引。
- [测试工厂](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#在测试中批量创建商品) 可通过 `errors.As` 取得 `*factory.RowError` 和失败行号。[队列测试](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#测试队列发布) 新增 `fake.Publisher.Verify()`，可检查未用完的预设和超额发布。HF Skills 1.2.17 同步更新示例与测试指引。
- [带条件的局部更新](https://github.com/hyperf/hf-docs/blob/main/data/database.md#带条件的局部更新) 新增 `Repository.UpdateColumnsWhere`，可在一条更新语句中同时检查主键、租户、软删除和预期版本。`UpdateColumns` 保留按主键更新的行为。HF Skills 1.2.16 同步数据库、校验和 ORM 指引。
- [重试优先未尝试的节点](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#重试优先未尝试的节点)。开启 `pool.SetPreferUntriedNodesOnRetry(true)` 后，Go HTTP RPC 优先选择本次调用尚未尝试的可用地址。手动选址可用 `pool.AcquireWithHistory`。默认关闭，保留原有尝试次数、健康检查和隔离阈值。HF Skills 1.2.15 同步更新服务发现、治理与 RPC 指引。
- [幂等 RPC 重试换址](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#幂等-rpc-重试换址) 可用 `pool.SetPreferDifferentNodeOnRetry(true)` 开启。Go 的普通和强类型 HTTP RPC 重试时优先其他可用节点，没有备选时仍按原有健康与快照规则选择。默认关闭，保留重试条件和总次数。HF Skills 1.2.14 同步服务发现、治理与 RPC 指引。
- [Consul HTTP 就绪检查](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#consul-http-就绪检查) 新增 `discovery.NewConsulWithHTTPCheck(cfg, "/readyz")`。服务仍在监听时，Consul 可按就绪响应将实例移出健康列表，恢复后继续使用原 RPC 地址和权重。`NewConsul` 仍默认检查 TCP 端口。HF Skills 1.2.13 更新了服务发现与部署指引。
- [独立 HTTP 服务摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#独立-http-服务摘流) 新增 `rpc.Server.BeginHTTPDrain()`。直接挂载的 `ServeHTTP` 停止接纳新 POST 并返回不可缓存的 503，已接纳的响应可以写完。顺序 TCP 和进程内调用保持可用。HF Skills 1.2.12 更新了 RPC 与部署指引。
- [顺序 TCP 服务摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#顺序-tcp-服务摘流) 新增 `rpc.Server.BeginTCPDrain()`。已接纳的请求可继续写回响应，之后的合法调用收到 `-32002`。同一服务器的 HTTP 和进程内调用保持可用。HF Skills 1.2.11 更新了 RPC 与部署指引。
- [多路复用服务摘流](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#多路复用服务摘流) 新增 `rpc.MultiplexServer.BeginDrain()`。已接纳的调用可继续写回响应，后续调用默认收到 `-32002`，心跳仍可用。HF Skills 1.2.10 更新了 RPC 与部署指引。
- 增加 [PHP Hyperf 与 Go 的 RPC 服务摘流验证](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#rpc-服务摘流)。用真实 Nacos 和常驻 PHP 客户端核对已进入的调用、旧地址上的 HTTP 503 和业务处理次数。HF Skills 1.2.9 同步更新下线指引。
- [Nacos 轮询与自动恢复](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#nacos-轮询与自动恢复) 提供 `Nacos.Watch`。查询失败时自动退避，恢复后继续更新原节点池，可配合快照时限停用旧地址。`Pool.Watch` 仍在首次错误时返回。修复 Nacos 将缺少健康标志的异常条目误当作不健康节点、导致误清空列表的问题。HF Skills 1.2.8 更新了服务发现指引。
- 服务发现可按节点池[限制旧地址的使用时间](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#限制旧地址的使用时间)。`pool.SetMaxSnapshotAge` 默认关闭，非空快照到期时选址返回 `discovery.ErrStaleSnapshot`。HF Skills 1.2.7 同步更新服务发现、RPC 和熔断指引。
- [PATCH 部分更新](https://github.com/hyperf/hf-docs/blob/main/web/request.md#用-patch-区分省略和零值) 可通过 `web.Bind` 和 `web.Optional[T].Get()` 区分省略、显式零值和可空字段的 `null`。HF Skills 1.2.6 增加了可运行的 HTTP 示例。
- [强类型 RPC 切换节点](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#强类型调用切换节点) 可用 `rpc.InvokeWithPool` 同时校验结果、回报节点健康并控制退避。修复空池误判为服务恢复、退避期间取消或下一次尝试被限流时误触熔断的问题。HF Skills 1.2.4 同步更新调用示例。
- 新增 [`hftest/fake` 测试替身](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md#验证出站请求和通知)。按实例记录队列发布尝试、HTTP 调用和具名事件。未预设的请求直接报错，测试结束可检查漏调和多调。HF Skills 1.2.5 更新了队列示例。
- 新增 [`hftest/factory` 测试数据工厂](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#在测试中批量创建商品)。用指定序号生成数据，派生状态互相独立。通过现有事务保存点批量写入，某行失败时撤销本批写入和提交钩子。HF Skills 1.2.3 增加可执行的订单示例。
- 增加 [Go 与 PHP Hyperf 多路复用 RPC 双向互通检查](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#在本机验证双向互通)。`make multiplex-interop` 分别使用上游 PHP 客户端和服务端，检查同一连接上的乱序响应、心跳、错误及上下文隔离。
- 新增 [`hftest` 应用测试包](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md)。在测试中用 `hftest.New(t, wired.Build)` 复用同一应用执行 HTTP 请求和命令，核对响应、字段错误和数据库行数，测试结束时自动关闭应用。新建离线项目随附此包，旧项目保留原测试入口。HF Skills 1.2.1 同步更新测试示例。
- [HF Skills 1.2.0](skills/hf-assistant/SKILL.md) 的唯一入口由 `hf-framework` 更名为 `hf-assistant`，用于开发、调试和测试 HF 业务应用。48 个主题标识和 5 个示例保留，旧入口没有别名。请按[升级与回退说明](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#升级与回退)迁移安装、脚本和显式调用。
- `hf update` 遇到无法识别或权限不安全的备份时，提示保留文件并核实来源。首次创建备份时，若其他工具已写入同名文件，更新会停止并保留该文件。帮助和 HF Skills 1.1.9 增补了[按提交升级与离线回退](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#按提交升级工具并离线回退)的步骤和单份备份限制。
- [`hf new --with rabbit`](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#在应用骨架中加入-rabbitmq) 可随附 RabbitMQ 发布器和依赖。`rabbit.NewPublisherWithOptions` 支持按需声明持久化 topic 交换机、在无确认且非强制路由时复用通道，并可限制空闲连接关闭时间。
- PHP Hyperf 的 `multiplex.default` 现在会在公开业务错误中保留处理器显式返回的[上下文](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#业务错误上下文与协议迁移)。`rpc.NewMultiplexServerWithOptions` 可按需兼容旧请求格式、映射协议错误，默认校验保持不变。
- `hf update` 遇到迁移前 `src/cmd/hf` 入口的备份时，会提示[核对并另存旧备份](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#另存旧入口的备份)，保留原文件。更新在替换前再次检查备份，回滚仍只接受当前入口。
- [`hf update --direct`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#直连复核主线版本) 支持单次直连 HF 源仓库检查或安装。通过代理检查主线且未发现更新时，文本输出提示缓存可能滞后。`--json` 字段、其他依赖的代理设置和校验策略保持不变。
- HF Skills 1.1.1 的源码移到根目录 `skills/`，可用 `hf skills` 管理，也可[通过 npx 安装](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#使用-npx-安装)。旧 CLI 无法从新目录在线更新，请先升级 CLI。已有受管安装可原地升级。
- [`hf update -f`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#更新-hf) 与 `hf update --force` 等价，可强制重装选定版本。HF Skills 1.1.1 同步更新了 `hf-cli` 主题。
- [HF Skills 1.1.0](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#升级与回退) 将 1.0.5 的 48 个独立技能合并为 `hf-framework`，旧名称保留为主题名。随包提供 5 个离线示例。升级前用 `hf skills update --dry-run` 核对文件变化，升级后可用 `hf skills update --rollback` 恢复上一版。
- **破坏性变更**　框架源码移到仓库根目录，主模块仍为 `github.com/hyperf/hf`。根包由 `bundle` 改名为 `hf`。子包导入路径去掉 `/src`，CLI 改用 `go install github.com/hyperf/hf/cmd/hf@main`。旧项目可固定到迁移前的提交 `605c490`，按[升级与回退步骤](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#从-src-布局迁移)同步更新依赖、随附运行时和装配代码。
- [PHP Hyperf 调用 Go 服务](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#php-hyperf-调用-go-服务)　新增 `rpc.NewMultiplexServer`，允许 PHP Hyperf 的 `multiplex.default` 客户端调用 Go 处理器。支持按通道并发响应、心跳、并发上限和断连取消。
- [开发手册](https://github.com/hyperf/hf-docs/blob/main/README.md)已迁至独立仓库。项目指南和 HF Skills 1.0.5 提供对应章节的入口。
- [进程内 LRU 缓存](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#进程内-lru-缓存)　使用 `lru.New`，按条数限制容量，命中更新淘汰顺序，固定有效期从最近一次写入计算。读写复制字节切片，无需启动 Redis。
- [MySQL 读池](https://github.com/hyperf/hf-docs/blob/main/data/database.md#在同一读池内轮换首选端点)支持在 `read_addrs` 中使用 `round_robin(...)`，让指定读池在新建物理连接时轮换首选端点。同一池内的副本共享连接上限，已有连接继续复用。默认读池和写池仍按配置顺序建连。
- [MySQL 组件](https://github.com/hyperf/hf-docs/blob/main/data/database.md#配置读写池和建连回退)关闭所建读写池的驱动日志，防止握手超时等诊断向标准错误泄露端点地址。全局 `mysql.SetLogger` 对这些池不再生效，其他池和返回错误不受影响。
- [RabbitMQ 原始消息发布](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#向已有-rabbitmq-交换机发布原始消息)　新增 `rabbit.NewPublisher`，复用连接向已有交换机逐条指定路由键、消息体和 AMQP 属性。可选发布确认和强制路由，结果不明时不会自动重发。
- [`hf build --force`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#覆盖构建)（简写 `-f`）可替换仅含 `app` 和匹配的 `SHA256SUMS` 的旧构建目录。默认仍拒绝覆盖。编译失败时保留旧产物，替换失败时尝试恢复。
- [`hf new`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md) 的全部预设新增默认首页 `GET /` 和项目级 `AGENTS.md`。首页返回 `{"method":"GET","message":"Hi, HF."}`。已有项目保持原样。
- [HF Skills](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md) 支持按项目或当前用户安装、检查、更新、回退和卸载。技能可独立于工具更新，受管文件有本地修改时保留原内容。
- **应用命令有不兼容变更。** [命令名改用空格分词](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#多词命令与旧项目升级)，例如 `hf run app info` 和 `./dist/app jobs status ID`。请同步修改旧版冒号声明、帮助、脚本与进程参数，重新生成装配并构建。新增 `hf make command "report daily"`，可用 `hf help --app report daily --dir DIR` 查询。
- [应用二进制](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#部署环境的只读查询)增加 `help`、`list`、`version` 和 `--version`，`describe routes` 支持按方法和路径筛选。业务同名命令优先。工具端也支持 `hf -h`、`hf make api --help` 和 `hf version --json`。构建时可通过 `HF_APP_VERSION`、`HF_APP_COMMIT` 写入应用版本和提交号。
- 新增可选的[编译期 AOP](https://github.com/hyperf/hf-docs/blob/main/core/aop.md)。使用 `hf go` 测试和运行，使用 `hf build` 发布。原生 Go 构建不会织入这些切面。为保持源码一致，`hf go` 暂不支持 `-overlay`。已有项目可按[迁移指南](https://github.com/hyperf/hf-docs/blob/main/core/aop-migration.md)逐个迁移目标。支持结构体注解、批量排除、单值与错误控制、切面模板和可选注释快照。关键绑定可使用 `aop.Require` 在未织入时阻止包初始化。
- [MySQL 组件](https://github.com/hyperf/hf-docs/blob/main/data/database.md#配置读写池和建连回退)保留 DSN 显式超时，支持逐项覆盖、多主机建连回退和读写池装配。新增[可选的只读回主示例](https://github.com/hyperf/hf-docs/blob/main/data/database.md#只对可重复的查询回主)。
- [组件安装和移除](https://github.com/hyperf/hf-docs/blob/main/core/components.md#预览组件变更)新增 `--dry-run`，在临时副本核对依赖、文件、命令和配置。[`hf upgrade --plan`](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#评估应用升级) 识别框架来源并提示升级注意事项。两种预览支持 JSON，保留原应用。
- [`hf doctor --system`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#环境诊断与-json-输出) 可在项目外检查当前 Go 工具链、工作区和工具来源。`doctor`、`check`、`new`、`build` 支持 `--json`，失败时提供错误码和修复建议。
- [`hf dev`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#开发时自动重启) 在源码或配置变更后重新编译并重启服务。重建失败时保留旧服务。默认只启动 HTTP，可通过 `--with` 选择队列消费者和调度进程。
- [`hf run` 和 `hf serve`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码运行应用) 可在业务子目录执行应用命令或启动 HTTP 服务，保留部署目录和校验文件。
- [主模块压缩包](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#模块下载范围)排除仓库研发记录，减少安装和更新时的模块下载量及缓存占用。应用依赖和最低 Go 版本保持不变。
- [`hf list --app` 和 `hf help --app`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) 可从项目子目录或指定目录查询应用命令，无需构建部署包。用 `hf help build`、`hf help make api` 查看工具命令的用法。
- 新增 [`hf list` 和 `hf describe`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#查看命令与装配)、[四个代码生成器](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md)以及应用的 JSON 帮助和静态路由查询。已注册的同名路由查询命令优先。
- 新建调度项目可使用 [`schedule list`](https://github.com/hyperf/hf-docs/blob/main/services/scheduler.md)。应用可[按需注册迁移命令](https://github.com/hyperf/hf-docs/blob/main/data/migrations.md#注册迁移命令)，提供只读状态、显式升级和单步回退。
- [`hf build` 生成的应用](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#查看应用帮助)支持顶层、`serve` 和业务命令的 `--help` 与 `-h`。原先单独接收帮助参数的命令可用 `app ping -- --help` 显式透传。
- [`hf update`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#更新-hf) 支持检查版本、按主线或正式版更新、指定版本、`--force` 同版本重装和离线回滚。终端显示下载量、编译包数和逐项校验进度，已有应用的依赖与生成代码保持不变。
- 新增 [安装和回滚演练](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#隔离验证安装和回滚)，可在 Linux 和 macOS 上分别核对本地代理安装、工具自检失败恢复及远端固定版本安装，输出 JSON 报告。
- [Redis 组件](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#控制重试与连接池)支持 ACL 用户名、读写超时、池大小和显式关闭命令重试。新增 [Redis Cluster 独立入口](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#使用-redis-cluster)，保留单机队列注入和集群重定向。
- [Redis 客户端](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#配置-redis)升级到 go-redis v9.17.3，修复反复拒绝连接后已完成的拨号请求在连接池中累积的问题。已有应用需检查其模块依赖并重新构建。
- [队列按键分区](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#按键分区处理同步任务)新增可选的 `queue.NewPartitions` 和 `Do`，让使用独立流和驱动的同步任务可以并发处理。补充 Redis 已执行 XACK 但客户端未收到回执时的对账与重放说明。
- [Sentry 发送队列](https://github.com/hyperf/hf-docs/blob/main/services/sentry.md#发送队列与过载)在构造和编码事务前检查容量，并为异常预留一个位置。新增可选的有界并发发送和按原因统计丢弃数，默认仍串行投递。优化事务编码和并发连接复用，可将发送并发上限设到 32。
- [Sentry 异常诊断](https://github.com/hyperf/hf-docs/blob/main/services/sentry.md#可选的异常诊断)支持按客户端配置脱敏摘要和应用包前缀，用 `sentry.WithStack` 记录业务错误的来源。默认仍以分类名上报。
- 修复 [Sentry HTTP 事务](https://github.com/hyperf/hf-docs/blob/main/services/sentry.md#http-事务)缺少请求分类的问题。匹配的路由按模板聚合，记录 HTTP 方法、路由来源和 `http.server` 操作，HTTP 事务不再携带请求编号标签。通用事务保持原有行为。
- [分组注册](https://github.com/hyperf/hf-docs/blob/main/services/governance.md)在 Consul 和 Nacos 上校验实例归属，回执丢失时一并核对未确认的注册。部署时需要实例查询权限，已占用的注册键会被拒绝。
- 补充 [Kafka、NATS](https://github.com/hyperf/hf-docs/blob/main/services/brokers.md) 和 [RabbitMQ](https://github.com/hyperf/hf-docs/blob/main/services/queue.md) 换主时的逐笔对账、重投与迟到确认处理说明。
- [GTID 定位会话](https://github.com/hyperf/hf-docs/blob/main/data/database.md)在事务外执行 SQL 前和事务回调前复核位置，避免切主后继续使用失效路由。执行器的公开接口不变，调用方请勿依赖其具体类型。
- [模型缓存](https://github.com/hyperf/hf-docs/blob/main/data/cache.md)新增 `WithInvalidations`，待失效的键可绕过 Redis 直接读主库。补充[多 Sentinel 故障转移](https://github.com/hyperf/hf-docs/blob/main/services/queue.md)和提交回执丢失后的恢复说明。
- CI 测试矩阵加入 Go 1.28 RC1，主模块和工作区的最低 Go 版本均保持不变。
- 补充[单服务支持范围](https://github.com/hyperf/hf-docs/blob/main/core/support.md)，说明上传空间耗尽、中间件重复调用下游和停机超时的处理边界。
- [组件开发](https://github.com/hyperf/hf-docs/blob/main/core/components.md)新增固定版本安装、兼容性检查和静态配置发布，支持按装配清单加载组件配置。
- [组件装配](https://github.com/hyperf/hf-docs/blob/main/core/components.md)支持按标记递归发现依赖和共享注册。`hf new --with` 新增 `database`、`redis`、`sentry`，队列自动引入 Redis。
- [Sentry](https://github.com/hyperf/hf-docs/blob/main/services/sentry.md) 新增按应用装配、结构化日志、计数、瞬时值与分布上报。可选用本地 CPU 剖析并关联请求链路。
- [可观测性](https://github.com/hyperf/hf-docs/blob/main/services/observability.md)新增跨队列生产跨度、业务日志关联、异常分类指标和可选的 [Sentry 组件](https://github.com/hyperf/hf-docs/blob/main/services/sentry.md)，支持异常、事务、操作轨迹及定时签到。
- [消息中间件](https://github.com/hyperf/hf-docs/blob/main/services/brokers.md)新增 Kafka 分区撤销保护、NATS JetStream 通配订阅和队列组，以及 NSQ 多节点消费发现。原有驱动入口保留。
- [异步队列](https://github.com/hyperf/hf-docs/blob/main/services/queue.md)新增 MySQL 事务回执、单次重试等待时间、按代次延迟重放，以及可选的 RabbitMQ 原生死信队列。
- [服务治理](https://github.com/hyperf/hf-docs/blob/main/services/governance.md)支持 Redis 共享限流、窗口熔断、自定义退避、加权随机、RPC 节点摘除与恢复，以及多服务注册回滚。原有默认策略保持不变。
- [双向游标分页](https://github.com/hyperf/hf-docs/blob/main/data/database.md)支持按主键或指定列翻页。排序值相同时按主键升序排列。
- [MySQL 反向迁移](https://github.com/hyperf/hf-docs/blob/main/data/migrations.md)可以从已有 InnoDB 表生成建表文件，保留索引并移除当前自增计数。
- [缓存失效补偿](https://github.com/hyperf/hf-docs/blob/main/data/cache.md)新增 PostgreSQL 支持。原 MySQL 构造函数继续可用。
- 补充断线恢复测试。提交结果未知时，框架不会自动重放事务。

## v0.1.0-beta.1（私有预发布候选）

本次整理 Alpha 主线已经具备的能力，确定首个 Beta 的试用范围。与最后一个 Alpha 候选提交相比，发行流程增加了独立的 Beta 压缩包、提交信息核对和离线新建应用检查。框架公开 API、应用模板和依赖保持不变。

### 支持范围

- 在 Linux/amd64 上用 Go 1.26.12 或 1.27.0 开发单服务应用。用 `hf` [创建工程](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md)、生成装配代码和检查依赖。应用可随附运行时，也可固定框架模块版本。
- [依赖注入](https://github.com/hyperf/hf-docs/blob/main/core/di.md)采用显式绑定。请求通过上下文传递取消信号，应用支持启动失败回收、停止接收请求和等待在途工作结束。
- [HTTP](https://github.com/hyperf/hf-docs/blob/main/web/request.md) 支持单监听器、JSON 和表单校验、上传中断清理。响应写出后发生异常时不会重发状态码。
- [ORM](https://github.com/hyperf/hf-docs/blob/main/data/orm.md) 支持保存事件、回读数据库生成值及事务回滚。[缓存](https://github.com/hyperf/hf-docs/blob/main/data/cache.md)刷新时会检查并发失效与回填。[队列](https://github.com/hyperf/hf-docs/blob/main/services/queue.md)支持 Redis Streams 消费接管和过期确认检查。

### 升级与已知限制

1. 升级 CLI 不会更新离线工程里的 `framework/`。按[安装、升级和回退](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md)在副本中验证应用。
2. Go 的严格类型校验与 PHP 有五组已知差异。迁移时逐项核对 JSON、表单输入和错误码。内部直接调用不会自动经过生成的切面包装。
3. MySQL 读位置依赖固定主从拓扑，切主后需要重建路由。同列并发更新可能覆盖，应用应自行处理冲突。
4. Redis 切主验证限于单 Sentinel 且记录已复制的场景。网络分区或异步复制丢失仍可能影响消息。重复投递需要业务侧持久化幂等键。
5. Linux/arm64 和 macOS 的 amd64、arm64 仅提供交叉构建。其他适配器、实验模块和多节点高可用部署不在本次支持承诺内。
