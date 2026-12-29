# 配置

[开发手册](../README.md) · [依赖注入](di.md) · [生命周期](lifecycle.md)

组件用 `ConfigProvider` 提供默认值，部署环境用 JSON 文件和环境变量调整参数。业务服务可以读取 `*config.Repository`，也可以直接注入已经解码和校验的结构体。

## 给组件声明默认值

在用 `hf new --preset minimal demo example.org/demo` 创建的应用中，新建 `modules/mailer/entry.go`。示例为邮件组件指定重试次数和间隔。`path=components.mailer` 将返回的整个对象放到该路径下，`//hyperf:options` 从同一路径读取数据。

~~~go
package mailer

import (
	"context"
	"errors"
	"fmt"
	"time"
)

//hyperf:config 100 path=components.mailer
func ConfigProvider(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"limit": 3,
		"retry": map[string]any{"delay": "250ms"},
	}, nil
}

//hyperf:options components.mailer
type Options struct {
	Limit uint8 `config:"limit"`
	Retry Retry `config:"retry"`
}

type Retry struct {
	Delay time.Duration `config:"delay"`
}

var ErrRetryPolicy = errors.New("invalid mail retry policy")

func (o *Options) Validate() error {
	if o.Limit == 0 || o.Retry.Delay <= 0 {
		return ErrRetryPolicy
	}
	return nil
}

//hyperf:command mailer info
func Info(_ context.Context, _ []string, o *Options) (string, error) {
	return fmt.Sprintf("limit=%d retry=%s", o.Limit, o.Retry.Delay), nil
}
~~~

在应用根目录 `demo/` 运行。最小应用已经在 `modules/app/base.go` 启用 `profile`。

~~~sh
hf generate .
hf check .
hf explain 'options components.mailer'
go run . mailer info
HF_CFG__COMPONENTS__MAILER__LIMIT=5 go run . mailer info
~~~

两次分别输出 `limit=3 retry=250ms` 和 `limit=5 retry=250ms`。把环境变量改成 `256` 会超出 `uint8` 的范围，改成 `0` 会触发 `Validate`，两种情况都会阻止应用启动。

## 选择配置提供器

顶层导出函数 `ConfigProvider` 可以自动发现。使用其他函数名时，在函数前加 `//hyperf:config`。根据配置来源选择签名。

| 签名 | 用法 |
| --- | --- |
| `func() map[string]any` | 返回静态默认值 |
| `func() (map[string]any, error)` | 加载失败时终止启动 |
| `func(context.Context) (map[string]any, error)` | 调用外部配置源时传播启动期限和取消信号 |

`path=` 可以放在任一签名的配置声明中。省略时将返回对象合并到根。路径最多 32 段，各段使用小写 `snake_case`，以英文字母开头。顶层的 `dependencies`、`commands`、`aspects`、`listeners`、`annotations` 和 `publish` 属于保留键。服务、命令和监听器请用对应的 Go 声明注册。

数字表示优先级，默认 `0`。数值大的提供器先执行，同优先级按包导入路径和文件名排序，再按文件内的声明顺序执行。多个提供器的对象递归合并，列表依次追加，重复标量收集成列表。例如先后给同一路径提供 `3` 和 `5`，得到 `[3,5]`，不能直接解码成整数。需要覆盖默认值时，应使用下面的环境配置层。

声明了 `path=` 或使用带错误返回值的签名后，生成器会提供 `wired.BuildContext(ctx)`。应用可以传入有期限的启动上下文，`wired.Build()` 仍可直接使用。加载器按顺序执行，遇到错误即终止。提供器应主动响应取消并释放临时资源。返回错误的诊断隐藏原错误文本，调用方仍可用 `errors.Is` 或 `errors.As` 识别原因。启动上下文的有效期见[生命周期](lifecycle.md)。

## 按环境覆盖配置

在一个本地配置提供器上写 `//hyperf:config profile` 即可启用。可以和优先级、路径组合使用。应用内只允许一个声明启用 `profile`，外部组件无法替应用启用。未启用时，装配器只加载 Go 提供器的默认值，内核仍读取专用运行参数。

启用后按下列顺序加载，后面的层覆盖前面的值。

1. 合并 Go 配置提供器的默认值。
2. 加载 `config/app.json`，再按当前装配清单加载可选的[组件配置](components.md) `config/components/<挂载路径>.json`，最后加载 `config/<环境名>.json`。`HF_CONFIG_DIR` 可以指定其他目录，`HF_ENV` 默认为 `local`。app.json 和环境文件都需要存在，没有额外设置的文件可写入 `{}`。
3. 用 `HF_CFG__` 变量覆盖已声明的标量。将路径转为大写，每段用双下划线连接。
4. 如果声明了 `hf_deployment.secret_files`，从 `HF_SECRETS_DIR` 指定的绝对路径读取对应的挂载文件。
5. 内核读取 `HF_HTTP_ADDR`、`HF_HTTP_MAX_JSON_BYTES` 和 `HF_SHUTDOWN_GRACE`，优先使用这些专用变量。`serve HOST:PORT` 仅改变该次监听地址。

例如在 `config/local.json` 的根对象中加入以下 `components` 配置，保留原有其他键。

~~~json
{
  "components": {
    "mailer": {"retry": {"delay": "1s"}}
  }
}
~~~

重新运行 `go run . mailer info` 得到 `limit=3 retry=1s`。配置文件的对象递归合并，其余值整体替换，显式 `null` 会保留键并将值设为 `nil`。修改文件后需要重新启动应用。

- JSON 文件应为常规 UTF-8 文件，每个不超过 1 MiB。根值为对象，各层键名使用小写 `snake_case`，不允许重复键。环境名以小写字母开头，可包含小写字母、数字、下划线和连字符，最长 64 个字符，不能使用 `app`。
- `HF_CFG__` 变量按已有值的类型解析，仅覆盖已声明的标量。布尔值只接受 `true` 或 `false`。整数使用规范十进制。未知变量、数组及数组元素、对象和 `null` 不会被覆盖。加载器不会自动读取 `.env`。
- 挂载密钥需要唯一的空字符串占位符，例如 `mailer.token` 对应文件名 `mailer.token`。不得再设置同路径的 `HF_CFG__` 变量。`hf_deployment` 还需要配置 `drain_delay` 和 `termination_grace`，参见[关闭时间预算](lifecycle.md)。避免将凭据写入源码、配置仓库或日志。

## 读取和校验配置

`//hyperf:options` 将配置解码成容器共享的只读快照。结构体须显式声明导出字段，每个字段都需要唯一的 `config` 标签。嵌套对象对应嵌套结构体，字段全部必填。缺少字段、未知键、`null`、匿名嵌入和未导出字段都会导致解码失败。

支持字符串、布尔值、整数、有限浮点数和 `time.Duration`。整数检查目标位宽，不会自动把数字字符串或浮点数转成整数。时长使用 `time.Duration` 或能被 `time.ParseDuration` 解析的字符串。指针、接口、切片、数组和映射字段需要自行读取和转换。

解码完成后会调用顶层指针的 `Validate() error`。可用 `errors.Is(err, config.ErrInvalidOptions)` 识别配置错误，用 `errors.As` 读取 `*config.OptionsError` 的 `Path` 和 `Reason`。自定义错误标记也可以用 `errors.Is(err, ErrRetryPolicy)` 检查。

需要按路径读取时，在构造函数或入口注入 `repo *config.Repository`。`repo.Get("components.mailer.limit", 3)` 在路径缺失时返回默认值，已存在的 `nil` 会原样返回。`repo.Has("components.mailer.limit")` 检查路径是否存在。`repo.Set` 更新当前仓库，不会改写既有结构体快照。可用 `config.Decode[Options](repo, "components.mailer")` 重新解码。

`hf generate` 和 `hf check` 只检查装配。`hf doctor` 可预检部署文件和运行参数，不会执行提供器、构造器或自定义校验。部署前应使用目标环境的实际配置启动应用。
