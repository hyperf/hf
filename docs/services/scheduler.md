# 定时任务

[开发手册](../README.md) · [异步队列](queue.md) · [部署与停机](deployment.md)

定时任务有两种常见用法。需要按时发起、允许排队执行的工作，可由 `schedule` 进程投递，交给 `worker` 消费。需要控制执行时区、多实例竞争和历史补跑时，使用 `schedule.SlotJob` 编写自己的调度命令。

## 启动调度器

准备独立的 Redis 6.2 或更高版本实例。在第一个终端创建项目并构建。`--with schedule` 会同时启用队列。

~~~bash
hf new --with schedule clock example.org/clock
cd clock
hf build .
export HF_CFG__REDIS__PREFIX=clock_dev
./dist/app schedule list
./dist/app worker
~~~

新建的调度项目提供 `schedule list`。它读取并验证当前环境的规则，默认输出 `tick UTC 0 * * * * *`。加 `--json` 可获得包含 `name`、`zone` 和 `rule` 的数组。该命令会装配应用，只列模板中的 `tick`，不启动调度器、不投递任务，也不检查其他进程是否存活。已有项目需自行添加对应命令。

默认 Redis 地址为 `127.0.0.1:6379`。若使用其他地址，给所有进程设置相同的 `HF_CFG__REDIS__ADDR`。第二个终端进入 `clock` 目录，启动查询结果的 HTTP 服务。

~~~bash
export HF_CFG__REDIS__PREFIX=clock_dev
./dist/app serve 127.0.0.1:19503
~~~

第三个终端进入同一目录，触发一次并读取异步结果。

~~~bash
export HF_CFG__REDIS__PREFIX=clock_dev
id=$(./dist/app schedule --once)
echo "$id"
curl -sS "http://127.0.0.1:19503/jobs/$id"
~~~

返回的 ID 格式为 `tick:<Unix 秒>`。若消费者尚未提交结果，查询会返回 404，稍后重复 `curl`。成功时响应中的 `value` 为 `scheduled`。`schedule --once` 先校验配置，再按当前 UTC 秒强制投递，即使当前时间未命中规则。同一前缀、同一秒内再次执行可以得到同一个 ID。

要持续调度，在第三个终端运行以下命令。按 Ctrl+C 停止。

~~~bash
HF_CFG__SCHEDULE__RULE='*/15 * * * * *' ./dist/app schedule
~~~

## 规则与时区

在 `config/app.json` 的 `schedule.rule` 设置默认规则，或像上例一样临时覆盖。模板按 UTC 调度，默认是每分钟第 0 秒。五段规则从分钟开始，六段规则在最前面增加秒。

| 规则 | 触发时间 |
| --- | --- |
| `0 9 * * *` | 每天 09:00 |
| `0 */10 * * * *` | 每十分钟的第 0 秒 |
| `0 30 8 * * 1-5` | 每周一到周五 08:30 |

默认解析器支持数字、列表、范围、星号和步长。若同时限定了日期和星期，两者都要满足。时区通过 `schedule.Config.Zone` 独立设置。使用 `Asia/Shanghai` 等名称时，运行环境需提供时区数据库，或在应用中导入 `_ "time/tzdata"`。夏令时回拨时，两个本地钟点相同但 UTC 时刻不同的任务可分别执行。

## 编写可补跑的多实例任务

例如每天上海时间 09:00 生成一次对账单。在 `clock` 项目中创建 `modules/app/billing.go`。用注入的 Redis 客户端保存租约和每次完成记录。示例先记录计划时间，实际项目可替换为幂等的对账操作。

~~~go
package app

import (
	"context"
	"errors"
	"log/slog"
	"time"
	_ "time/tzdata"

	"github.com/hyperf/hf/src/config"
	"github.com/hyperf/hf/src/schedule"
	"github.com/redis/go-redis/v9"
)

//hyperf:command billing run
func Bill(ctx context.Context, args []string, rc *redis.Client, cfg *config.Repository) (string, error) {
	prefix, _ := cfg.Get("redis.prefix", nil).(string)
	job, err := schedule.NewSlotJob(schedule.Config{
		Name: "billing", Rule: "0 9 * * *", Zone: "Asia/Shanghai",
		Redis: rc, LeaseKey: prefix + ":cron:billing", TTL: 30 * time.Second,
	}, 48*time.Hour, func(ctx context.Context, tick time.Time) error {
		slog.InfoContext(ctx, "billing", "scheduled_at", tick)
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	switch len(args) {
	case 0:
		return "", job.Run(ctx)
	case 1:
		tick, err := time.Parse(time.RFC3339, args[0])
		if err != nil {
			return "", err
		}
		err = job.RunAt(ctx, tick)
		if errors.Is(err, schedule.ErrSlotDone) {
			return "already completed", nil
		}
		return "completed", err
	default:
		return "", errors.New("usage: billing run [RFC3339]")
	}
}
~~~

在 `clock` 目录生成装配，补跑一次历史任务并重复提交。使用同一 Redis 前缀，且该时刻尚无成功记录时，第一次输出 `completed`，第二次输出 `already completed`。

~~~bash
hf generate .
go run . billing run 2025-01-06T09:00:00+08:00
go run . billing run 2025-01-06T09:00:00+08:00
~~~

不带参数运行 `go run . billing run` 即可持续调度。`Run` 只等待将来的触发点，停机期间错过的任务需自行选择补跑时刻。`RunAt` 要求已到达、符合规则的整秒。回调收到计划时刻的 UTC 值，业务幂等键可由任务名和这个时间组成。

## 并发和失败处理

- `schedule.New` 创建的 `Job` 默认只防止同一对象并发执行。需要跨实例互斥时，同时配置 Redis、专用的 `LeaseKey` 和 `TTL`。普通租约在操作完成后释放，晚到的实例仍可能再次执行。
- `NewSlotJob` 额外记录成功的时刻。所有副本应共享规则、时区和同一租约键。示例的租约有效期为 30 秒，自动续租，完成记录保留 48 小时。过期后允许重新执行，按补跑窗口及触发频率安排保留期。
- `Run` 跳过重叠执行和已有完成记录的时刻。遇到其他错误会退出循环。续租失败或持有者变化时回调收到取消信号，可通过 `errors.Is(err, schedule.ErrLeaseLost)` 判断失去租约。处理失败应记录并告警，核对外部操作后再补跑。
- 需要直接发布到消息系统时，可用 `schedule.NewSlotPublisher`，生成的消息 ID 形如 `billing:<Unix 秒>`。投递成功只代表队列已接受消息。若投递成功后进程未能写入完成记录，补跑仍可能重复投递，消费端也需要幂等保护。
