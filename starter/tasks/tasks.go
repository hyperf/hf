// Package tasks integrates the starter's string jobs with the Redis job queue,
// Redis Streams, distributed cron slots and trace propagation.
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/hyperf/hf/telemetry"
	"github.com/redis/go-redis/v9"
)

var (
	ErrInvalid  = errors.New("tasks: invalid configuration, ID or value")
	ErrConflict = errors.New("tasks: ID already in use")
	ErrNotFound = errors.New("tasks: result not found")

	userID = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")
	tickID = regexp.MustCompile("^tick:[0-9]{1,19}$")
)

const (
	jobName        = "jobs"
	defaultSuccess = 24 * time.Hour
)

// Retention controls fresh successes in NewExclusive. Zero values select the
// defaults. Durations must be whole milliseconds. Success must cover the
// five-second execution lease and Result must be at least as long as Success.
type Retention struct {
	Success time.Duration // Successful queue records and schedule slots. Default 24 hours.
	Result  time.Duration // From first result insertion, without refresh. Default 48 hours.
}

// Tasks is safe to share. Redis and the optional recorder belong to the caller.
type Tasks struct {
	cfg       redisjob.Config
	producer  *redisjob.Queue
	rec       *telemetry.Recorder
	resultTTL time.Duration // Positive only for the explicitly exclusive mode.
}

// New prepares the producer without creating streams or starting background work.
// Give all processes of one application a shared, dedicated prefix.
func New(client *redis.Client, prefix string, rec *telemetry.Recorder) (*Tasks, error) {
	return newTasks(client, prefix, rec, Retention{Success: defaultSuccess})
}

// NewExclusive opts into bounded retention on a dedicated single-group ticket
// stream. All participants must agree on the prefix and retention policy. Work
// requires Redis 7+ with XINFO, XDEL and XGROUP DELCONSUMER permissions.
// Existing results retain their TTL. A stored result still reserves
// the ID after the queue record expires. Reuse needs both to have expired.
// Dead jobs are retained for explicit recovery as with New.
func NewExclusive(client *redis.Client, prefix string, rec *telemetry.Recorder, retention Retention) (*Tasks, error) {
	if retention.Success == 0 {
		retention.Success = defaultSuccess
	}
	if retention.Result == 0 {
		retention.Result = 48 * time.Hour
	}
	if retention.Result < retention.Success || retention.Result%time.Millisecond != 0 {
		return nil, ErrInvalid
	}
	return newTasks(client, prefix, rec, retention)
}

func newTasks(client *redis.Client, prefix string, rec *telemetry.Recorder, retention Retention) (*Tasks, error) {
	if prefix == "" {
		return nil, ErrInvalid
	}
	cfg := redisjob.Config{
		Redis: client, Prefix: prefix + ":tasks", Attempts: 3, Backoff: time.Second,
		Timeout: 2 * time.Second, Lease: 5 * time.Second, Retention: retention.Success,
	}
	q, err := redisjob.New(cfg)
	if err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	return &Tasks{cfg: cfg, producer: q, rec: rec, resultTTL: retention.Result}, nil
}

func validValue(value string) bool {
	return len(value) > 0 && len(value) <= 4096 && utf8.ValidString(value)
}

func validID(id string) bool { return userID.MatchString(id) || tickID.MatchString(id) }

func (t *Tasks) resultKey(id string) string { return t.cfg.Prefix + "|result|" + id }

// Result returns ErrNotFound before completion and after result expiry.
func (t *Tasks) Result(ctx context.Context, id string) (string, error) {
	if !validID(id) {
		return "", ErrInvalid
	}
	return telemetry.Measure(ctx, t.rec, "redis", "jobs.result", func(ctx context.Context) (string, error) {
		v, err := t.cfg.Redis.Get(ctx, t.resultKey(id)).Result()
		if errors.Is(err, redis.Nil) {
			return "", ErrNotFound
		}
		return v, err
	})
}

// Publish enqueues a string once per ID. Retries with the same value retain
// the first producer's trace. IDs containing ':' are reserved for schedules.
func (t *Tasks) Publish(ctx context.Context, id, value string) error {
	if !userID.MatchString(id) || !validValue(value) {
		return ErrInvalid
	}
	return t.publish(ctx, id, value)
}

func (t *Tasks) publish(ctx context.Context, id, value string) error {
	_, err := telemetry.Measure(ctx, t.rec, "producer", "jobs.publish", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, t.enqueue(ctx, id, value)
	})
	return err
}

func (t *Tasks) enqueue(ctx context.Context, id, value string) error {
	if t.resultTTL == 0 {
		// Preserve the legacy read-only fast path for permanent results.
		old, err := t.cfg.Redis.Get(ctx, t.resultKey(id)).Result()
		if err == nil {
			return compare(old, value)
		}
		if !errors.Is(err, redis.Nil) {
			return err
		}
	}
	msg, err := telemetry.Job(ctx, id, jobName, value)
	if err != nil {
		return err
	}
	if t.resultTTL > 0 {
		var old string
		var found bool
		old, found, err = t.producer.PublishIfNoResult(ctx, msg, t.resultKey(id))
		if found {
			return compare(old, value)
		}
	} else {
		err = t.producer.Publish(ctx, msg)
	}
	if !errors.Is(err, redisjob.ErrConflict) {
		return err
	}
	// A retry may have new trace metadata. Compare only the business value
	// of the authoritative record, without recording a fictitious delivery.
	record, err := t.producer.Lookup(ctx, id)
	if err != nil {
		return err
	}
	if record.State == "dead" {
		return ErrConflict
	}
	return (*telemetry.Recorder)(nil).JobHandler(func(_ context.Context, m queue.Message) error {
		body, err := decode(m)
		if err != nil {
			return err
		}
		return compare(body, value)
	})(ctx, record.Message)
}

func compare(old, value string) error {
	if old != value {
		return ErrConflict
	}
	return nil
}

func decode(m queue.Message) (string, error) {
	var value string
	if m.Name != jobName || !validID(m.ID) || json.Unmarshal(m.Payload, &value) != nil || !validValue(value) {
		return "", queue.Permanent(ErrInvalid)
	}
	return value, nil
}

func (t *Tasks) handle(ctx context.Context, m queue.Message) error {
	value, err := decode(m)
	if err != nil {
		return err
	}
	_, err = telemetry.Measure(ctx, t.rec, "redis", "jobs.commit", func(ctx context.Context) (bool, error) {
		key := t.resultKey(m.ID)
		inserted, err := t.cfg.Redis.SetNX(ctx, key, value, t.resultTTL).Result()
		if err != nil || inserted {
			return inserted, err
		}
		// A lost acknowledgment can repeat the handler after the first SETNX.
		old, err := t.cfg.Redis.Get(ctx, key).Result()
		if err == nil && old != value {
			return false, queue.Permanent(ErrConflict)
		}
		return false, err
	})
	return err
}

// Work pumps due jobs and consumes their delivery tickets until cancellation
// or failure. It closes only its own stream driver on exit.
func (t *Tasks) Work(ctx context.Context) error {
	cfg := t.cfg
	open := redisstream.New
	if t.resultTTL > 0 {
		open = redisstream.NewExclusiveWithCleanup
	}
	driver, err := open(redisstream.Config{
		Client: cfg.Redis, Stream: cfg.Prefix + "|stream", Group: jobName,
	})
	if err != nil {
		return err
	}
	defer driver.Close()
	cfg.Driver, cfg.Handler = driver, t.rec.JobHandler(t.handle)
	q, err := redisjob.New(cfg)
	if err != nil {
		return err
	}
	return q.Run(ctx, 50*time.Millisecond, 32)
}
