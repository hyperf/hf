# 构建、部署与优雅停机

[开发手册](../README.md) · [配置](../core/config.md) · [应用生命周期](../core/lifecycle.md) · [指标与追踪](observability.md)

同一份应用可以运行 HTTP 服务、队列消费者或调度器。构建时生成一个可执行文件，部署时通过环境和挂载文件设置配置，进程管理器用不同命令启动各个角色。

## 构建并验证最小应用

以下示例在 Linux 主机上构建适用于同一架构的可执行文件。先安装 Go 和 `hf`，准备一个未使用的项目目录。

~~~bash
hf new --preset minimal portal example.org/portal
cd portal
hf doctor .
go test -mod=readonly ./...
CGO_ENABLED=0 hf build .
(cd dist && sha256sum -c SHA256SUMS)
./dist/app --version --json
./dist/app list --json
./dist/app describe routes --method GET --path /readyz --json
~~~

在发布流水线里，可为 `hf build` 设置 `HF_APP_VERSION` 和 `HF_APP_COMMIT`，把实际应用版本和提交号写入部署包。未设置的值显示为 `unknown`。构建后修改环境变量不会改变包内的版本信息。

成功后会得到 `dist/app` 和 `dist/SHA256SUMS`，校验输出 `app: OK`。构建过程检查装配文件并以只读模块模式编译，不启动应用。若项目依赖 CGO，请选择带有目标动态库的运行环境并调整构建参数。

- 装配文件过期时，在项目根目录执行 `hf generate .`，检查生成内容并重新构建。
- `dist` 已存在时构建会中止。先把需要保留的旧版本移到项目之外，或在新的工作目录构建。
- 通过可信渠道同时交付二进制和校验文件，在目标机器重新校验。运行配置和密钥单独管理，避免把它们嵌入二进制、镜像层或构建参数。

## 区分离线查询和部署预检

[内置查询](../quick-start/cli.md#部署环境的只读查询)能在没有源码、配置和 Go 工具链的环境中运行。上例依次核对构建版本、命令清单和就绪探针的路由声明。最后一条只返回 `GET /readyz` 的方法和路径。去掉两个筛选条件还会看到 `GET /healthz`。

内置查询在进入 `main` 前返回，不能据此判断配置或依赖是否可用。应用如果注册了同名业务命令，运行条件由业务决定。脚本可以用 `./dist/app --version --json` 和 `./dist/app --help --json` 直接查询构建版本和命令清单。

`app info` 和 `app preflight` 会装配应用。前者输出应用名、环境和启用的功能。后者使用与 `/readyz` 相同的依赖检查，成功返回 0，失败返回非零，检查完直接退出，不监听 HTTP 端口。仅查看用法可运行 `./dist/app app preflight --help`。

## 使用生产配置

下列命令在 `portal` 目录执行。示例保留本地监听地址，便于先检查配置和探针。

~~~bash
export HF_CONFIG_DIR="$PWD/config"
export HF_ENV=production
export HF_CFG__APP__NAME=portal
./dist/app app info
./dist/app app preflight
./dist/app serve 127.0.0.1:19503
~~~

预检成功时输出 `production preflight OK`。应用读取 `app.json` 和 `production.json`，在另一个终端分别访问两个探针。

~~~bash
curl -fsS http://127.0.0.1:19503/healthz
curl -fsS http://127.0.0.1:19503/readyz
~~~

`/healthz` 返回 `ok`，用于检查进程存活。`/readyz` 成功返回 `ready`，依赖未就绪时返回 503，用于控制流量分配。`HF_ENV=prod` 和 `HF_ENV=production` 选择不同的配置文件，只有后者支持模板的 `app preflight` 命令。切换环境本身不会开启 TLS、身份认证或授权。

## 带数据库和 Redis 的项目

`hf new --preset service` 创建的项目还包含商品目录、Redis 缓存、队列、调度、RPC 与观测。使用 `--with` 选择组件的项目按实际依赖提供配置。

| 组件 | 生产环境需要提供的值 | 预检和就绪检查 |
| --- | --- | --- |
| 所有项目 | `HF_CFG__APP__NAME` | 检查应用可正常装配 |
| ORM | 挂载 `database.dsn` 文件，内容为单行 MySQL DSN | 验证可查询 `hf_catalog` 的 `id`、`name` 两列 |
| 缓存、队列或调度 | `HF_CFG__REDIS__ADDR`、`HF_CFG__REDIS__PREFIX`，挂载 `redis.password` | 检查 Redis `PING` |

在生成的 `config/production.json` 中核对 `hf_deployment.secret_files`，将所列文件挂载到应用专用目录。以下是完整服务项目中的配置示例，实际部署时替换地址和目录。

~~~bash
export HF_ENV=production
export HF_CONFIG_DIR=/etc/portal/config
export HF_SECRETS_DIR=/run/secrets/portal
export HF_CFG__APP__NAME=portal
export HF_CFG__REDIS__ADDR=redis.internal:6379
export HF_CFG__REDIS__PREFIX=portal_prod
./dist/app app preflight
~~~

- `HF_SECRETS_DIR` 要用绝对路径。挂载文件名包含点号，例如 `/run/secrets/portal/database.dsn`。每个文件不超过 64 KiB，内容为非空单行 UTF-8，可带一个末尾换行。普通配置文件应为常规文件。
- 密钥在 JSON 中保留空字符串占位。对应的 `HF_CFG__DATABASE__DSN` 和 `HF_CFG__REDIS__PASSWORD` 不能同时设置，即使值为空也会造成冲突。挂载与应用用户应使用合适的只读权限。
- 首次使用示例商品目录时，由具备相应权限的独立进程执行 `./dist/app catalog migrate`，再进行预检。日常启动与探针不会自动建表。需要管理业务表的版本时，在应用中[单独注册迁移命令](../data/migrations.md#注册迁移命令)。依赖检查通过只能确认相应读操作或连接成功，仍要验证业务写权限。
- 在进程管理器中为不同角色单独配置命令。若使用参数数组，按词传入命令，例如 `["/app", "jobs", "run"]`。`serve` 处理 HTTP 和 RPC，`worker` 处理示例字符串任务，`jobs run` 消费可重试的注册任务，`schedule` 运行定时调度。详见[异步队列](queue.md)和[定时任务](scheduler.md)。

## 构建容器镜像

对前面的最小应用，可在 Linux 目标架构上使用生成的 Dockerfile。先停止占用相同端口的旧服务。以下命令在 `portal` 根目录执行，配置目录须允许容器用户读取。

~~~bash
docker build -t portal:local .
docker run --rm --stop-timeout 40 \
  -e HF_ENV=production -e HF_CFG__APP__NAME=portal \
  -v "$PWD/config:/config:ro" \
  -p 127.0.0.1:19503:8080 portal:local serve
~~~

模板从 `scratch` 构建，使用 `65532:65532` 运行，默认监听容器内的 `0.0.0.0:8080`。上例只向宿主机回环地址发布端口。容器没有 shell、系统 CA 证书或外部时区数据库。需要这些资源时请调整镜像，若任务要写入本地文件，请挂载可写目录并设置 `HF_JOB_DIR`。容器内的 Redis 和数据库地址应使用该容器可达的地址。

## 滚动更新和停机预算

1. 启动新实例，确认 `/readyz` 成功，再把流量分配给它。若使用[服务发现](discovery.md)，在监听就绪后注册新地址。
2. 从上游移除旧实例，向旧 HTTP 进程发送 SIGTERM。生成的服务会在摘流期拒绝新业务请求和就绪探针，返回 503，已注册的存活探针仍可用。
3. 摘流期结束后关闭监听器并等待在途请求。HTTP 宽限期到达时，框架取消受管请求并关闭连接。等待同步处理器返回后，再逆序停止组件、释放资源。
4. 观察退出结果和错误日志。后台消费者及调度器是独立进程，需分别停止并等待退出。自建后台工作必须响应取消，避免超出进程管理器的强制终止时限。

生成的 `production.json` 默认把 `drain_delay` 设为 2 秒，`shutdown.grace` 设为 15 秒，`termination_grace` 设为 40 秒。HTTP 和停止钩子各预留一个宽限期，因此要满足 `drain_delay + 2 × shutdown.grace < termination_grace`。默认还余 8 秒供资源释放和调度使用。进程管理器的实际终止时限需要另外配置。

自行管理应用时，使用 `app.BeginDrain()` 让存活探针在摘流期间继续工作。若需直接请求关闭，可从同步回调调用 `app.RequestShutdown()`，它会同时拒绝新探针和命令。外部管理程序可用 `app.Shutdown(ctx)` 限制本次等待时间，超时后清理继续。详见[应用生命周期](../core/lifecycle.md)。
