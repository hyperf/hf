package checkout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/counter"
	"github.com/hyperf/hf/dag"
	"github.com/hyperf/hf/process"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/kafka"
	"github.com/hyperf/hf/queue/nats"
	"github.com/hyperf/hf/queue/nsq"
	"github.com/hyperf/hf/queue/outbox"
	"github.com/hyperf/hf/queue/rabbit"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/hyperf/hf/schedule"
	"github.com/hyperf/hf/task"
	"github.com/redis/go-redis/v9"
)

const auditJob = "order.audit"

func enqueueAudit(ctx context.Context, tx outbox.Executor, id string) error {
	m, err := queue.NewMessage("audit:"+id, auditJob, id)
	if err != nil {
		return err
	}
	return outbox.Enqueue(ctx, tx, m)
}

func ConfigProvider() map[string]any {
	driver := os.Getenv("HF_JOB_DRIVER")
	if driver == "" {
		driver = "redis"
	}
	rule := os.Getenv("HF_JOB_RULE")
	if rule == "" {
		rule = "*/5 * * * * *"
	}
	return map[string]any{"jobs": map[string]any{"driver": driver, "rule": rule}}
}

type Jobs struct {
	store outbox.Store
	open  func() (queue.Driver, error)
	redis *redis.Client
	rule  string
}

func openBroker(driver, endpoint string, rc *redis.Client) (queue.Driver, error) {
	const topic = "hf.audit"
	const group = "hf-audit"
	switch driver {
	case "redis":
		return redisstream.New(redisstream.Config{Client: rc, Stream: "hf:orders:audit", Group: group})
	case "rabbit":
		return rabbit.New(rabbit.Config{URL: endpoint, Queue: topic})
	case "kafka":
		return kafka.New(kafka.Config{Brokers: strings.Split(endpoint, ","), Topic: topic, Group: group})
	case "nats":
		return nats.New(nats.Config{URL: endpoint, Stream: "HF_AUDIT", Subject: topic, Durable: group})
	case "nsq":
		return nsq.New(nsq.Config{Address: endpoint, Topic: topic, Channel: group})
	default:
		return nil, errors.New("HF_JOB_DRIVER must be redis, rabbit, kafka, nats or nsq")
	}
}

//hyperf:provide
func NewJobs(db *sql.DB, rc *redis.Client, cfg *config.Repository) *Jobs {
	driver, _ := cfg.Get("jobs.driver", "").(string)
	rule, _ := cfg.Get("jobs.rule", "").(string)
	endpoint := os.Getenv("HF_JOB_ENDPOINT")
	// Binding commands must not require a live broker. A command owns its driver.
	return &Jobs{store: outbox.Store{DB: db}, redis: rc, rule: rule, open: func() (queue.Driver, error) { return openBroker(driver, endpoint, rc) }}
}

// One task owns the user transaction until its entire graph joins.
func auditOrder(ctx context.Context, tx *sql.Tx, m queue.Message) error {
	var id string
	if err := json.Unmarshal(m.Payload, &id); err != nil || m.ID != "audit:"+id {
		return queue.Permanent(errors.New("invalid audit payload"))
	}
	g, err := dag.New(2,
		dag.Node{Name: "exists", Run: func(c context.Context) error {
			var actual string
			if e := tx.QueryRowContext(c, "SELECT id FROM m3_orders WHERE id=?", id).Scan(&actual); e != nil {
				return e
			}
			if actual != id {
				return queue.Permanent(errors.New("order ID mismatch"))
			}
			return nil
		}},
		dag.Node{Name: "record", DependsOn: []string{"exists"}, Run: func(c context.Context) error {
			if _, e := tx.ExecContext(c, "INSERT INTO hf_order_audit VALUES(?,1) ON DUPLICATE KEY UPDATE writes=writes+1", id); e != nil {
				return e
			}
			if os.Getenv("M3_INJECT") == "1" && os.Getenv("HF_AUDIT_FAIL") == id {
				return errors.New("controlled audit failure")
			}
			return nil
		}})
	if err != nil {
		return err
	}
	_, err = g.Run(ctx)
	return err
}

func stopResult(ctx context.Context, err error) error {
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

//hyperf:command worker
func Worker(ctx context.Context, args []string, j *Jobs) (output string, resultErr error) {
	if len(args) != 0 {
		return "", errors.New("usage: shop worker")
	}
	d, err := j.open()
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, d.Close()) }()
	pool, err := task.New(1)
	if err != nil {
		return "", err
	}
	defer pool.Shutdown(context.WithoutCancel(ctx))
	var registry queue.Registry
	var attempts counter.Local
	err = registry.Handle(auditJob, j.store.Wrap(func(c context.Context, tx *sql.Tx, m queue.Message) error {
		f, e := task.Submit(c, pool, func(work context.Context) (struct{}, error) {
			if _, e := attempts.Add(work, 1); e != nil {
				return struct{}{}, e
			}
			return struct{}{}, auditOrder(work, tx, m)
		})
		if e != nil {
			return e
		}
		// The task sees cancellation through c. Never release tx while it is running.
		_, e = f.Wait(context.WithoutCancel(c))
		return e
	}))
	if err != nil {
		return "", err
	}
	worker, err := queue.NewWorker(&registry, queue.Policy{Attempts: 3, Timeout: 3 * time.Second, Backoff: 50 * time.Millisecond, DeadLetter: j.store.DeadLetter})
	if err != nil {
		return "", err
	}
	err = worker.Run(ctx, d)
	n, _ := attempts.Load(context.WithoutCancel(ctx))
	return fmt.Sprintf(`{"attempts":%d}`, n), stopResult(ctx, err)
}

func (j *Jobs) relay(ctx context.Context, loop bool) (output string, resultErr error) {
	d, err := j.open()
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, d.Close()) }()
	count := 0
	job, err := schedule.New(schedule.Config{Name: "audit-relay", Rule: j.rule, Zone: "UTC", Redis: j.redis, LeaseKey: "hf:lease:audit", TTL: 10 * time.Second}, func(c context.Context) error {
		run, cancel := context.WithTimeout(c, 15*time.Second)
		defer cancel()
		n, e := j.store.Relay(run, d, outbox.Config{ReceiptWait: time.Minute, Batch: 100, MaxSends: 5})
		count += n
		if loop && e != nil && c.Err() == nil {
			fmt.Fprintln(os.Stderr, "audit relay failed; retrying due jobs on the next tick")
			return nil
		}
		return e
	})
	if err != nil {
		return "", err
	}
	if loop {
		err = stopResult(ctx, job.Run(ctx))
	} else {
		err = job.RunOnce(ctx)
	}
	return fmt.Sprintf(`{"published":%d}`, count), err
}

//hyperf:command reconcile
func Reconcile(ctx context.Context, args []string, j *Jobs) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: shop reconcile")
	}
	return j.relay(ctx, false)
}

//hyperf:command schedule
func Schedule(ctx context.Context, args []string, j *Jobs) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: shop schedule")
	}
	return j.relay(ctx, true)
}

//hyperf:command supervise
func Supervise(ctx context.Context, args []string) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: shop supervise")
	}
	path, e := os.Executable()
	if e != nil {
		return "", e
	}
	report, e := process.Run(ctx, process.Config{Path: path, Args: []string{"worker"}, Stdout: os.Stderr, Stderr: os.Stderr, MaxRestarts: 3, Grace: 8 * time.Second})
	body, _ := json.Marshal(report)
	return string(body), stopResult(ctx, e)
}

//hyperf:command job-status
func JobStatus(ctx context.Context, args []string, db *sql.DB) (string, error) {
	if len(args) != 1 || !strings.HasPrefix(args[0], "audit:") {
		return "", errors.New("usage: shop job-status audit:<id>")
	}
	var state string
	var sends, writes, failed int
	var generation uint64
	e := db.QueryRowContext(ctx, "SELECT state,sends,failed_attempts,generation,COALESCE((SELECT writes FROM hf_order_audit WHERE order_id=?),0) FROM hf_jobs WHERE job_id=?", strings.TrimPrefix(args[0], "audit:"), args[0]).Scan(&state, &sends, &failed, &generation, &writes)
	if errors.Is(e, sql.ErrNoRows) {
		return `{"state":"absent"}`, nil
	}
	if e != nil {
		return "", e
	}
	body, e := json.Marshal(map[string]any{"state": state, "sends": sends, "failed": failed, "generation": generation, "writes": writes})
	return string(body), e
}

//hyperf:command replay
func Replay(ctx context.Context, args []string, db *sql.DB) (string, error) {
	if len(args) != 1 || !strings.HasPrefix(args[0], "audit:") {
		return "", errors.New("usage: shop replay audit:<id>")
	}
	err := (outbox.Store{DB: db}).Replay(ctx, args[0])
	return `{"state":"pending"}`, err
}
