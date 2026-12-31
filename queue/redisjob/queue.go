// Package redisjob stores delayed jobs and their execution state in Redis.
// It sends only opaque delivery tickets via a queue.Driver. Reserve a separate
// prefix and broker destination for each logical subscriber.
package redisjob

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/redis/go-redis/v9"
)

var (
	ErrConflict   = errors.New("redisjob: ID or generation conflict")
	ErrNotFound   = errors.New("redisjob: no such job")
	ErrLeaseLost  = errors.New("redisjob: execution lease lost")
	errState      = errors.New("redisjob: malformed job state")
	prefixPattern = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,100}$")
)

// Config borrows Redis and Driver. The application owns their lifetime.
// Omit both Driver and Handler on a producer that never consumes or pumps.
// Handler should perform one attempt. Worker.Handle uses the queue's scope,
// deadline and retry policy for this delivery, including its dead-letter limit.
// Attempts counts the initial execution. RetryDelays overrides Backoff and
// repeats the final delay. Both settings are snapshotted at first dispatch.
type Config struct {
	Redis       *redis.Client
	Prefix      string
	Driver      queue.Driver
	Handler     queue.Handler
	Attempts    int
	Backoff     time.Duration
	RetryDelays []time.Duration
	Timeout     time.Duration // Cooperative handler timeout. Must be shorter than Lease.
	Lease       time.Duration // Publication receipt deadline and hard ownership bound.
	Retention   time.Duration // Deduplication window after success. Dead jobs remain until replay.
}

// Record is a snapshot. Reason is a category, never a raw callback error.
type Record struct {
	Message  queue.Message `json:"message"`
	State    string        `json:"state"`
	Attempts int           `json:"attempts"`
	Reason   string        `json:"reason,omitempty"`
	NextAt   time.Time     `json:"next_at"`
}

// Queue manages dispatch, delivery and replay of Redis-backed jobs.
type Queue struct {
	cfg                           Config
	due, dead, ticketName, delays string
}

var _ queue.Publisher = (*Queue)(nil)

//go:embed transition.lua
var source string
var transition = redis.NewScript(source)
var candidates = redis.NewScript(`
local t=redis.call('TIME')
local now=tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)
return redis.call('ZRANGEBYSCORE',KEYS[1],'-inf',now,'LIMIT',0,ARGV[1])`)

func whole(d time.Duration) bool { return d >= 0 && d%time.Millisecond == 0 }

// New validates cfg and borrows its Redis client and optional delivery driver.
func New(cfg Config) (*Queue, error) {
	if cfg.Redis == nil || (cfg.Driver == nil) != (cfg.Handler == nil) || !prefixPattern.MatchString(cfg.Prefix) ||
		cfg.Attempts < 1 || cfg.Attempts > 10000 || !whole(cfg.Timeout) || cfg.Timeout == 0 ||
		!whole(cfg.Lease) || cfg.Lease <= cfg.Timeout || !whole(cfg.Retention) || cfg.Retention < cfg.Lease ||
		!whole(cfg.Backoff) || len(cfg.RetryDelays) > 1000 {
		return nil, errors.New("redisjob: require Redis, driver/handler pair or neither, prefix, 1..10000 attempts and whole milliseconds with 0 < timeout < lease <= retention")
	}
	delays := []int64{cfg.Backoff.Milliseconds()}
	if len(cfg.RetryDelays) > 0 {
		delays = make([]int64, len(cfg.RetryDelays))
		for i, d := range cfg.RetryDelays {
			if !whole(d) {
				return nil, errors.New("redisjob: invalid retry delay")
			}
			delays[i] = d.Milliseconds()
		}
	}
	cfg.RetryDelays = nil
	raw, _ := json.Marshal(delays)
	return &Queue{cfg: cfg, due: cfg.Prefix + "|due", dead: cfg.Prefix + "|dead", ticketName: "hf.ticket.v1." + cfg.Prefix, delays: string(raw)}, nil
}

func (q *Queue) key(id string) string { return q.cfg.Prefix + "|job|" + id }

func (q *Queue) change(ctx context.Context, op, id string, args ...any) ([]string, error) {
	return q.transition(ctx, op, id, "", args...)
}

func (q *Queue) transition(ctx context.Context, op, id, resultKey string, args ...any) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keys := []string{q.key(id), q.due, q.dead}
	if resultKey != "" {
		keys = append(keys, resultKey)
	}
	result, err := transition.Run(ctx, q.cfg.Redis, keys, append([]any{op, id}, args...)...).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("redisjob %s: %w", op, err)
	}
	if len(result) == 0 {
		return nil, errState
	}
	switch result[0] {
	case "conflict":
		return nil, ErrConflict
	case "missing":
		return nil, ErrNotFound
	case "lost":
		return nil, ErrLeaseLost
	case "ok", "skip", "send", "work", "result":
		return result, nil
	default:
		return nil, errState
	}
}

// Publish enqueues an immediate job. Run or Pump must be active to relay it.
func (q *Queue) Publish(ctx context.Context, m queue.Message) error { return q.Dispatch(ctx, m, 0) }

// Dispatch accepts a new generation-zero message. Repeating the same encoded
// body is a no-op, even if the existing job was delayed or already completed.
func (q *Queue) Dispatch(ctx context.Context, m queue.Message, delay time.Duration) error {
	_, _, err := q.dispatch(ctx, m, delay, "")
	return err
}

// PublishIfNoResult atomically returns an existing Redis string (found=true)
// or publishes as in Publish. Use a separate result key for this ID, in the
// same Redis slot as the queue. Neither path changes the result or its TTL.
func (q *Queue) PublishIfNoResult(ctx context.Context, m queue.Message, resultKey string) (value string, found bool, err error) {
	if resultKey == "" {
		return "", false, queue.ErrInvalid
	}
	return q.dispatch(ctx, m, 0, resultKey)
}

func (q *Queue) dispatch(ctx context.Context, m queue.Message, delay time.Duration, resultKey string) (string, bool, error) {
	if !whole(delay) || m.Generation != 0 {
		return "", false, queue.ErrInvalid
	}
	raw, err := queue.Encode(m)
	if err != nil {
		return "", false, err
	}
	r, err := q.transition(ctx, "dispatch", m.ID, resultKey, raw, delay.Milliseconds(), q.cfg.Attempts, q.delays)
	if err != nil {
		return "", false, err
	}
	if len(r) == 2 && r[0] == "result" {
		return r[1], true, nil
	}
	return "", false, nil
}

// Pump takes one bounded snapshot of due IDs. Missing confirmations are
// retried after the lease. The return count is successful broker publishes,
// not completed jobs. Concurrent pumpers race via per-job atomic claims.
func (q *Queue) Pump(ctx context.Context, limit int) (int, error) {
	if q.cfg.Driver == nil {
		return 0, errProducer
	}
	if limit < 1 || limit > 1000 {
		return 0, errors.New("redisjob: batch must be 1..1000")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	ids, err := candidates.Run(ctx, q.cfg.Redis, []string{q.due}, limit).StringSlice()
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, id := range ids {
		owner := rand.Text()
		result, e := q.change(ctx, "claim", id, owner, q.cfg.Lease.Milliseconds())
		if e != nil {
			return sent, e
		}
		if result[0] == "skip" {
			continue
		}
		if len(result) != 3 || result[0] != "send" {
			return sent, errState
		}
		gen, e := strconv.ParseUint(result[2], 10, 64)
		if e != nil {
			return sent, errState
		}
		data, _ := json.Marshal(result[1])
		ticket := queue.Message{ID: id, Name: q.ticketName, Generation: gen, Payload: data}
		pub, cancel := context.WithTimeout(ctx, q.cfg.Lease)
		e = q.cfg.Driver.Publish(pub, ticket)
		cancel()
		if e != nil {
			return sent, e
		}
		sent++
		if _, e = q.change(ctx, "published", id, owner); e != nil {
			return sent, e
		}
	}
	return sent, nil
}

// Lookup returns ErrNotFound for unknown or expired successful jobs.
func (q *Queue) Lookup(ctx context.Context, id string) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	h, err := q.cfg.Redis.HGetAll(ctx, q.key(id)).Result()
	if err != nil {
		return Record{}, err
	}
	if len(h) == 0 {
		return Record{}, ErrNotFound
	}
	m, e1 := queue.Decode([]byte(h["body"]))
	gen, e2 := strconv.ParseUint(h["generation"], 10, 64)
	n, e3 := strconv.Atoi(h["attempts"])
	at, e4 := strconv.ParseInt(h["at"], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || m.ID != id || m.Generation != 0 {
		return Record{}, errState
	}
	m.Generation = gen
	r := Record{Message: m, State: h["state"], Attempts: n, Reason: h["reason"]}
	if at != 0 {
		r.NextAt = time.UnixMilli(at).UTC()
	}
	return r, nil
}

// Dead lists up to limit parked IDs, oldest first (ties sort by ID).
func (q *Queue) Dead(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("redisjob: batch must be 1..1000")
	}
	return q.cfg.Redis.ZRange(ctx, q.dead, 0, int64(limit-1)).Result()
}

// Replay checks the observed generation before resetting the attempt budget.
// Tickets issued before the replay can no longer start work.
func (q *Queue) Replay(ctx context.Context, id string) error {
	r, err := q.Lookup(ctx, id)
	if err != nil {
		return err
	}
	if r.State != "dead" {
		return ErrConflict
	}
	return q.ReplayAt(ctx, id, r.Message.Generation)
}

// ReplayAt atomically requires a dead job at the operator's observed generation.
// A stale request cannot reset a later generation's exhausted retry budget.
func (q *Queue) ReplayAt(ctx context.Context, id string, generation uint64) error {
	return q.ReplayAfter(ctx, id, generation, 0)
}

// ReplayAfter schedules a dead job against the Redis clock. The state check,
// generation change and delayed enqueue are one atomic operation.
func (q *Queue) ReplayAfter(ctx context.Context, id string, generation uint64, delay time.Duration) error {
	if !whole(delay) {
		return queue.ErrInvalid
	}
	_, err := q.change(ctx, "replay", id, generation, delay.Milliseconds())
	return err
}
