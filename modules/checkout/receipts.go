package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/kafka"
	"github.com/hyperf/hf/queue/rabbit"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/hyperf/hf/schedule"
	"github.com/redis/go-redis/v9"
)

// Tickets must not share the original audit worker's destination.
func receiptDriver(kind string, rc *redis.Client) (queue.Driver, error) {
	const topic = "hf.receipts"
	const group = "hf-receipts"
	endpoint := os.Getenv("HF_JOB_ENDPOINT")
	switch kind {
	case "redis":
		return redisstream.New(redisstream.Config{Client: rc, Stream: "hf:receipts:stream", Group: group, Idle: 10 * time.Second})
	case "rabbit":
		return rabbit.New(rabbit.Config{URL: endpoint, Queue: topic})
	case "kafka":
		return kafka.New(kafka.Config{Brokers: strings.Split(endpoint, ","), Topic: topic, Group: group})
	}
	return nil, errors.New("jobs: select redis, rabbit or kafka")
}

func validReceipt(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == id
}

// The projection itself is idempotent even if a process stops between writing
// its result and recording job completion. There is no cross-store transaction.
func (j *Jobs) receiptWorker(prefix string) (*queue.Worker, error) {
	var jobs queue.Registry
	save := func(ctx context.Context, id string, value any) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return j.redis.SetNX(ctx, prefix+":result:"+id, raw, 24*time.Hour).Err()
	}
	err := queue.Register(&jobs, "order.receipt", func(ctx context.Context, id, order string) error {
		if !validReceipt(order) || id != "receipt:"+order {
			return queue.Permanent(queue.ErrInvalid)
		}
		var amount string
		if err := j.store.DB.QueryRowContext(ctx, "SELECT amount FROM m3_orders WHERE id=?", order).Scan(&amount); err != nil {
			return err
		}
		return save(ctx, id, map[string]string{"id": order, "amount": amount})
	})
	if err != nil {
		return nil, err
	}
	err = queue.Register(&jobs, "order.count", func(ctx context.Context, id string, _ struct{}) error {
		var total int64
		if err := j.store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM m3_orders").Scan(&total); err != nil {
			return err
		}
		return save(ctx, id, map[string]int64{"count": total})
	})
	if err != nil {
		return nil, err
	}
	// One attempt here. Redis owns the retry schedule across restarts.
	return queue.NewWorker(&jobs, queue.Policy{})
}

func encoded(value any) (string, error) {
	b, err := json.Marshal(value)
	return string(b), err
}

//hyperf:command jobs
func Receipts(ctx context.Context, args []string, j *Jobs, cfg *config.Repository) (output string, resultErr error) {
	usage := errors.New("usage: shop jobs enqueue ORDER [DELAY] | work | status ID | dead | replay ID | schedule [UNIX_SECOND]")
	if len(args) == 0 {
		return "", usage
	}
	kind, _ := cfg.Get("jobs.driver", "").(string)
	if kind != "redis" && kind != "rabbit" && kind != "kafka" {
		return "", errors.New("jobs: select redis, rabbit or kafka")
	}
	prefix := "hf:receipts:" + kind
	options := redisjob.Config{Redis: j.redis, Prefix: prefix, Attempts: 3, RetryDelays: []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}, Timeout: 3 * time.Second, Lease: 5 * time.Second, Retention: 48 * time.Hour}
	if args[0] == "work" && len(args) == 1 {
		worker, err := j.receiptWorker(prefix)
		if err != nil {
			return "", err
		}
		d, err := receiptDriver(kind, j.redis)
		if err != nil {
			return "", err
		}
		defer func() { resultErr = errors.Join(resultErr, d.Close()) }()
		options.Driver, options.Handler = d, worker.Handle
	}
	q, err := redisjob.New(options)
	if err != nil {
		return "", err
	}
	switch {
	case args[0] == "work" && len(args) == 1:
		return "stopped", stopResult(ctx, q.Run(ctx, 50*time.Millisecond, 64))
	case args[0] == "enqueue" && (len(args) == 2 || len(args) == 3):
		if !validReceipt(args[1]) {
			return "", usage
		}
		var delay time.Duration
		if len(args) == 3 {
			delay, err = time.ParseDuration(args[2])
			if err != nil {
				return "", usage
			}
		}
		m, e := queue.NewMessage("receipt:"+args[1], "order.receipt", args[1])
		if e != nil {
			return "", e
		}
		return m.ID, q.Dispatch(ctx, m, delay)
	case args[0] == "status" && len(args) == 2:
		record, e := q.Lookup(ctx, args[1])
		if e != nil {
			return "", e
		}
		raw, e := j.redis.Get(ctx, prefix+":result:"+args[1]).Bytes()
		if e != nil && !errors.Is(e, redis.Nil) {
			return "", e
		}
		return encoded(struct {
			redisjob.Record
			Result json.RawMessage `json:"result,omitempty"`
		}{record, raw})
	case args[0] == "dead" && len(args) == 1:
		ids, e := q.Dead(ctx, 100)
		if e != nil {
			return "", e
		}
		return encoded(ids)
	case args[0] == "replay" && len(args) == 2:
		return args[1], q.Replay(ctx, args[1])
	case args[0] == "schedule" && (len(args) == 1 || len(args) == 2):
		slot, e := schedule.NewSlotPublisher(schedule.Config{Name: "orders", Rule: j.rule, Zone: "UTC", Redis: j.redis, LeaseKey: prefix + ":cron", TTL: 5 * time.Second}, 24*time.Hour, q, "order.count", struct{}{})
		if e != nil {
			return "", e
		}
		if len(args) == 1 {
			return "stopped", stopResult(ctx, slot.Run(ctx))
		}
		sec, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || sec <= 0 || args[1] != strconv.FormatInt(sec, 10) {
			return "", usage
		}
		e = slot.RunAt(ctx, time.Unix(sec, 0))
		if errors.Is(e, schedule.ErrSlotDone) {
			return "already completed", nil
		}
		if errors.Is(e, schedule.ErrOverlap) {
			return "busy", nil
		}
		return "orders:" + args[1], e
	}
	return "", usage
}
