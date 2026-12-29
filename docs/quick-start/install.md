# 安装

[开发手册](../README.md) · [创建第一个服务](overview.md)

## 环境要求

- Git 和 Go。建议使用 Go 1.26.12 或 1.27.0。主模块最低要求仍为 Go 1.26.0，完整工作区要求 Go 1.26.12。CI 另测 Go 1.28 RC1 的兼容性。下文使用 Linux 或 macOS 的命令行。
- 首次构建 `hf` 需要下载 Go 模块，或者预先准备好本地模块缓存。
- 最小应用不需要 PHP、Swoole、数据库或容器。示例请求使用支持 `--json` 的 curl，也可使用任意 HTTP 客户端。

## 快速安装

~~~sh
go install github.com/hyperf/hf/src/cmd/hf@main
hf version
~~~

`@main` 安装主线提交，适合试用新模块。需要可复现的构建时请[按提交安装](#按提交安装)。如果在 Linux 或 macOS 上找不到命令，可在当前终端执行以下命令。

~~~sh
hf_bin=$(go env GOBIN)
export PATH="${hf_bin:-$(go env GOPATH)/bin}:$PATH"
hf version
~~~

## 更新已安装的命令

运行 `hf update --check` 核对当前版本、目标版本和安装路径，确认后运行 `hf update`。旧版 `hf help` 中没有 `update` 时，先重新执行[快速安装](#快速安装)，再用 `command -v hf` 核对终端实际调用的文件。包管理器安装的工具请通过原渠道更新。目标版本相同时可用 `hf update --force` 重新安装。更多选项见[更新 hf](cli.md#更新-hf)。

## 模块下载范围

通过 Go 模块代理安装或更新时，主线的 HF 模块压缩包仅包含主模块文件。仓库中的研发记录由独立的模块边界隔离，应用无需添加依赖。已缓存的旧版本大小保持不变。

直连 Git 时，Go 会先获取源码再筛选主模块文件。此时实际传输量可能高于 `hf update` 显示的模块压缩包大小。需要完整仓库时请[从源码安装](#从源码安装命令行工具)。

## 直接从 GitHub 安装

默认代理尚未同步主线或返回不完整的模块信息时，可用 Git 直接读取 HF 仓库。以下设置只影响这一条安装命令，保留已有的 `GONOPROXY` 或 `GOPRIVATE` 规则，其他依赖继续使用原来的代理。

~~~sh
GONOPROXY="github.com/hyperf/hf,${GONOPROXY:-${GOPRIVATE:-}}" go install github.com/hyperf/hf/src/cmd/hf@main
hf version
~~~

若刚安装的 `hf` 检查更新时提示 `refusing to downgrade`，先对比 `hf version` 和提示中的目标版本。代理可能缓存了较早的提交，可用相同方式直接检查主线。

~~~sh
GONOPROXY="github.com/hyperf/hf,${GONOPROXY:-${GOPRIVATE:-}}" hf update --check --channel main
~~~

## 从源码安装命令行工具

选择一个工作目录，在同一个终端执行以下命令。这里把 `hf` 放到当前用户的 `~/.local/bin`，应用项目与框架源码分别存放。

~~~sh
go version
git clone https://github.com/hyperf/hf.git
mkdir -p "$HOME/.local/bin"
(cd hf && GOWORK=off go build -o "$HOME/.local/bin/hf" ./src/cmd/hf)
export PATH="$HOME/.local/bin:$PATH"
hf version
~~~

版本输出包含构建版本、工具链和平台。源码构建可能显示伪版本，缺少版本信息时显示 `devel`。如需在新终端继续使用，可把上面的 `export PATH` 写进 shell 启动文件。运行 `command -v hf` 确认当前命令来自刚才的目录。

## 按提交安装

主线的 Go 模块为 `github.com/hyperf/hf`。使用与目标版本相同的 CLI 创建项目。新路径的第一个版本发布前，可在仓库外的空目录把当前主线解析为精确版本，再将版本固定到消费项目中。以下命令先核对远端提交。若希望复现先前的安装，可把 `REVISION` 设置为迁移后的已核对提交号。

~~~sh
export GOWORK=off
module=github.com/hyperf/hf
REVISION=${REVISION:-$(git ls-remote https://github.com/hyperf/hf.git refs/heads/main | cut -f1)}
test -n "$REVISION"
version=$(go list -m -f '{{.Version}}' "$module@$REVISION")
export GOBIN="$PWD/bin"
go install -trimpath "$module/src/cmd/hf@$version"
"$GOBIN/hf" version
"$GOBIN/hf" new --require "$version" shop example.org/shop
"$GOBIN/hf" doctor shop
(cd shop && go list -m -json github.com/hyperf/hf && go test -mod=readonly ./...)
~~~

检查 CLI 和框架均为上面解析出的版本，且没有指向本地目录的 `Replace`。在访问受限的镜像上，需要预先配置 Git 凭据和该模块的 `GOPRIVATE` 规则。不要把令牌放进仓库 URL 或项目文件。

## 固定模块版本

先在[发行页](https://github.com/hyperf/hf/releases)核对标签和该提交的 `go.mod`。只有声明 `module github.com/hyperf/hf` 的版本才可用于新路径。迁移前的 `v0.1.0-beta.1` 候选声明了旧模块路径，不能将该版本号直接套用到新路径。以下示例复用上一节解析出的版本。

~~~sh
export GOWORK=off
export GOBIN="$HOME/.local/bin"
go install -trimpath "github.com/hyperf/hf/src/cmd/hf@${version:?set version}"
"$GOBIN/hf" version
"$GOBIN/hf" new --require "$version" pinned example.org/pinned
"$GOBIN/hf" doctor pinned
(cd pinned && go test -mod=readonly ./...)
~~~

输出应包含 `framework github.com/hyperf/hf` 和目标版本。固定模块工程没有随附的 `framework/`，首次构建需要能下载依赖。

## 隔离验证安装和回滚

在 Linux 或 macOS 上使用已核对的干净 HF 源码仓库、Python 3.9 以上版本和本机 Go 工具链。临时目录需位于仓库外。脚本会下载缺少的依赖，并为安装创建独立的 `GOBIN`、模块缓存和编译缓存。它只更新临时工具，退出时清理临时项目和程序。报告建议保存在仓库外。

~~~sh
out=$(mktemp -d)
python3 -B scripts/cli6_distribution.py > "$out/local.json"
python3 -B scripts/cli6_distribution.py --remote "$(git rev-parse HEAD)" > "$out/remote.json"
~~~

本地演练把同一份源码放到文件代理的两个临时版本中。它会从空缓存安装，再移除代理上的目标 ZIP、保留 Go 查询弃用信息所需的版本列表，验证二次安装命中缓存。随后检查同版本强制重装、指定版本更新和离线回滚。为检查恢复流程，第三个测试程序仅在替换后的自检中故意失败。脚本核对当前程序与备份均已恢复，并比对随附运行时项目和固定模块项目的文件摘要，包括后者的 `dist/`。

远端演练要求当前提交已在 GitHub 公开可读。脚本直连 GitHub 解析完整提交号，保留 Go 公共校验和验证，安装解析出的固定版本并执行 `hf update --check`。新提交的校验和可能尚未同步。重试耗尽后请保留失败信息，稍后在同一提交重试。

两份 JSON 分别记录宿主平台、工具链、版本、耗时、文件大小和 SHA-256。主模块 ZIP 需排除 `plans/` 和 Git 工作树的 `.git` 指针文件，压缩后最多 8 MiB，展开后最多 16 MiB。`local-prebuilt` 使用本次生成的临时归档，`cross-build` 只检查目标文件的构建信息，`executed` 为 `false`。这些步骤不会上传程序或创建发行版。

## 校验发行包

旧路径 Beta 候选的单服务验证环境为 Linux/amd64，Go 1.26.12 或 1.27.0。该候选的 Linux/arm64、macOS/amd64 和 macOS/arm64 只有交叉构建检查。在可信的 GitHub Pre-release 中核对提交和工具链，下载四个压缩包和 `SHA256SUMS` 到独立目录。下例以旧路径的 Beta 候选为例，在包含四个压缩包和 `SHA256SUMS` 的目录中执行，使用 GNU 工具验证 Linux/amd64 包。

~~~sh
sha256sum -c SHA256SUMS
mkdir -p unpacked
tar -xzf hf-v0.1.0-beta.1-linux-amd64.tar.gz -C unpacked
cat unpacked/BUILD.txt
./unpacked/hf version
~~~

核对 `BUILD.txt` 中的提交与预期一致。校验清单能检查文件完整性，来源仍需独立确认。发行包的版本应为 `hf v0.1.0-beta.1`。文件名包含 `-preview-` 的包是单独的预览构建。私有模块需要 Git 读取权限。

## 评估应用升级

在消费项目根目录、业务子目录或指定目录执行下列命令。工具查找最近的 `go.mod`，不跨越无关模块。可以在没有 Go 模块代理的环境中执行。

~~~sh
hf upgrade --plan
hf upgrade --plan --json .
~~~

计划只读应用源码。它以当前 `hf` 为比较参照，无需查询远端，也不会替换应用、工具或依赖。JSON 的 `data.target` 表示工具构建版本，本地开发构建可能显示 `devel`。在 `data.framework` 中读取模块路径、声明的版本和来源。

| `kind` | 下一步 |
| --- | --- |
| `bundled` | 应用替换到随附的 `./framework`。对照当前工具的运行时源文件和许可文件。`missing` 表示缺少最小运行时的必备文件，`local-only` 表示仅本地存在，`differs` 表示内容不同。差异可能来自历史版本或本地修改。可选组件只比较已有文件，无法推断原始版本和预设 |
| `pinned` | 核对 `require` 与拟采用的精确版本，另查实际解析的模块图 |
| `local-replacement` | 本地目录覆盖了版本声明，先单独备份并核实来源及未提交修改 |
| `module-replacement` | 复核 `replacement` 中的替代模块及版本 |

`legacy: true` 表示 `require`、生效的模块替换目标或随附的 `framework/go.mod` 仍声明旧路径，请先按[模块迁移说明](#从旧模块迁移)核对。新旧模块同时出现在 `require` 中或相同来源的 `replace` 指向不同目标时会报告冲突。精确版本的替换优先于通配替换。计划只分析单模块声明，忽略外部工作区。请在副本中验证目标依赖、重新生成装配并对照升级前后的命令清单和应用测试。

## 升级和回退

升级前保存可运行的旧 CLI、应用源码、`go.mod`、`go.sum`（如有）、`framework/`（离线工程）和生成清单。若已有冒号分隔的命令，请在副本里[更新命令名和启动参数](cli.md#多词命令与旧项目升级)。在工程副本使用目标 CLI 执行 `hf generate .`、`hf check .` 和 `GOWORK=off go test -mod=readonly ./...`，再运行应用自身的验收命令。使用固定模块时，额外核对 `go list -m -json github.com/hyperf/hf` 的版本和替换路径，避免仍使用旧的本地运行时。

若应用已使用新模块路径，且目标版本已可下载，可在工程副本里从默认离线工程切换到固定模块。以下命令保留旧运行时目录供回退，解除本模块的本地替换。先检查 `go.mod`，若有按版本设置的其他替换项，先逐项核对。

~~~sh
export GOWORK=off
module=github.com/hyperf/hf
go mod edit -dropreplace="$module" -require="$module@${version:?set version}"
go mod download "$module"
go list -mod=readonly -m -json "$module"
hf generate .
hf check .
go test -mod=readonly ./...
~~~

确认 `Version` 为目标版本且没有 `Replace`。默认订单应用可额外执行 `go run -mod=readonly . notify 42`，预期得到 `handled notify:42`。

回退时还原完整应用和原 CLI，重新生成并比对 `wired/manifest.json`，再执行测试与同一条验收命令。应用回退不会撤销数据库迁移、Redis 消息或已经提交的外部操作，这些数据变更需单独安排兼容与恢复。

## 从旧模块迁移

旧模块 `github.com/hyperf/hyperf-go` 与新模块 `github.com/hyperf/hf` 在 Go 中具有不同的包标识。命令仍为 `hf`。在应用副本中完成以下操作，确认通过后再替换原应用。

1. 备份旧 CLI、应用源码、生成清单和模块文件。框架源码仓库可用 `git remote set-url origin https://github.com/hyperf/hf.git` 更新远端。
2. 同步更新自有代码、组件和测试的 import，以及 `go.mod` 的 require 和 replace。离线工程用新版 CLI 按原预设和原 `--with` 选项创建临时项目，核对并更新随附的 `framework/` 和它的 `go.mod`。固定模块工程使用上面解析的新版本。
3. 在应用根目录设置 `export GOWORK=off`。如果已有切面包装文件，先用新版 CLI 逐包运行 `hf weave`，例如 `hf weave ./modules/orders`。这能在装配前更新包装文件中的旧导入路径。
4. 依次执行 `hf generate .`、`hf check .` 和 `go test ./...`。检查 `go list -m all` 中是否仍有依赖引入旧模块。若存在，先同步升级该依赖再传递跨包类型。

## 检查环境

~~~sh
hf new --preset minimal checkapp example.org/checkapp
hf doctor checkapp
(cd checkapp && go test ./...)
~~~

出现 `assembly OK` 说明本地工具链可以读取应用、解析声明并比对生成结果。`doctor` 不会启动服务或连接数据库。业务配置是否有效，还要通过实际启动或应用测试验证。

## 常见问题

**提示目标目录已存在。** `hf new` 需要一个尚不存在的目录。先在原目录运行 `hf doctor .` 检查已有工程，或者给新应用换一个名称。

**Go 提示当前目录不属于工作区。** 在框架仓库外创建应用。若应用位于另一个已有 `go.work` 下，可以用 `GOWORK=off go test ./...` 单独测试应用模块。

**执行 `hf update --force` 后版本没变。** `--force` 会重新安装解析到的版本。先用 `hf update --check --channel main --json` 核对 `target`，再与[直接从 GitHub 查询](#直接从-github-安装)的结果比较。确认要使用直连主线时，运行下列命令。它只对本次更新调整代理选择。

~~~sh
GONOPROXY="github.com/hyperf/hf,${GONOPROXY:-${GOPRIVATE:-}}" hf update --channel main
hf version
hf list
~~~

**运行 `./dist/app --help` 提示 `unknown command "--help"`。** 用 `type -a hf` 和 `hf version` 核对终端实际使用的工具。确认使用新版后，把旧的 `dist/` 移到安全位置，再在应用根目录运行 `hf build .`。构建拒绝覆盖已有目录。检查命令成功后再运行 `./dist/app --help`。直接执行 `go build` 不会加入这套[内置帮助、版本和路由查询](cli.md#查看应用帮助)。

**升级了 hf，应用仍找不到新的 API。** 默认应用的 `go.mod` 通过 `replace` 指向本地 `framework/`。更新命令行工具不会改动已经生成的应用。先在相邻目录用新版工具生成相同预设，核对运行时和依赖差异，更新应用的运行时后重新生成并执行测试。
