package tasks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/queue/redisjob"
	"github.com/redis/go-redis/v9"
)

func TestExclusiveRetention(t *testing.T) {
	c := redis.NewClient(&redis.Options{})
	defer c.Close()
	for _, r := range []Retention{
		{Success: 4 * time.Second}, {Success: 5*time.Second + 1}, {Result: -1},
		{Success: 8 * time.Second, Result: 7 * time.Second}, {Result: 48*time.Hour + 1},
	} {
		if _, err := NewExclusive(c, "jobs", nil, r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v: %v", r, err)
		}
	}
	s, err := NewExclusive(c, "jobs", nil, Retention{})
	if err != nil {
		t.Fatal(err)
	}
	if s.cfg.Retention != 24*time.Hour || s.resultTTL != 48*time.Hour {
		t.Fatal("unexpected default retention")
	}
}

// Expire the two keys separately so each ID reuse boundary is observable
// without a wall-clock sleep. No existing permanent result may acquire a TTL.
func TestM16TasksLiveExclusive(t *testing.T) {
	legacy, _ := livePair(t)
	c := legacy.cfg.Redis
	s, err := NewExclusive(c, strings.TrimSuffix(legacy.cfg.Prefix, ":tasks"), nil, Retention{Success: 8 * time.Second, Result: 16 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const id = "reusable"
	old := s.resultKey("legacy")
	if err := c.Set(ctx, old, "unchanged", 0).Err(); err != nil {
		t.Fatal(err)
	}
	background(t, s.Work)
	if err := s.Publish(ctx, "legacy", "unchanged"); err != nil {
		t.Fatal(err)
	}
	if ttl, err := c.PTTL(ctx, old).Result(); err != nil || ttl != -1 {
		t.Fatalf("legacy result TTL: %s, %v", ttl, err)
	}
	if err := s.Publish(ctx, id, "first"); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, s, id, "first")
	result, job := s.resultKey(id), s.cfg.Prefix+"|job|"+id
	for key, want := range map[string]time.Duration{result: 16 * time.Second, job: 8 * time.Second} {
		if ttl, err := c.PTTL(ctx, key).Result(); err != nil || ttl <= 0 || ttl > want {
			t.Fatalf("%s TTL %v: %v", key, ttl, err)
		}
	}
	if ok, err := c.PExpire(ctx, result, 12*time.Second).Result(); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, key := range []string{job, result} {
		if err := s.Publish(ctx, id, "first"); err != nil {
			t.Fatal(err)
		}
		if err := s.Publish(ctx, id, "second"); !errors.Is(err, ErrConflict) {
			t.Fatal("missing conflict", err)
		}
		if ttl, err := c.PTTL(ctx, result).Result(); err != nil || ttl <= 0 || ttl > 12*time.Second {
			t.Fatalf("replay extended TTL: %s, %v", ttl, err)
		}
		if key == result {
			if _, err := s.producer.Lookup(ctx, id); !errors.Is(err, redisjob.ErrNotFound) {
				t.Fatal("re-enqueued while result retained", err)
			}
		}
		if ok, err := c.PExpire(ctx, key, 0).Result(); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	if _, err := s.Result(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired result still visible", err)
	}
	if err := s.Publish(ctx, id, "second"); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, s, id, "second")
}

// Inject the state left by another producer after the job expires but its
// result is still present. Do this immediately before sending the Lua command
// to catch implementations that checked the result in an earlier round trip.
type beforeDispatch struct{ store func() error }

func (h *beforeDispatch) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *beforeDispatch) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *beforeDispatch) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if h.store != nil && (cmd.Name() == "evalsha" || cmd.Name() == "eval") {
			store := h.store
			h.store = nil
			if err := store(); err != nil {
				return err
			}
		}
		return next(ctx, cmd)
	}
}

func TestM16TasksLiveDelayedDispatch(t *testing.T) {
	a, b := livePair(t)
	tasks, err := NewExclusive(a.cfg.Redis, strings.TrimSuffix(a.cfg.Prefix, ":tasks"), nil, Retention{})
	if err != nil {
		t.Fatal(err)
	}
	h := new(beforeDispatch)
	a.cfg.Redis.AddHook(h)
	ctx := t.Context()
	for _, value := range []string{"same", "different"} {
		id := value
		h.store = func() error {
			return b.cfg.Redis.Set(ctx, b.resultKey(id), "same", time.Minute).Err()
		}
		err = tasks.Publish(ctx, id, value)
		if h.store != nil || (value == "same" && err != nil) || (value == "different" && !errors.Is(err, ErrConflict)) {
			t.Fatal("delayed producer", id, err)
		}
		if _, err := tasks.producer.Lookup(ctx, id); !errors.Is(err, redisjob.ErrNotFound) {
			t.Fatal("recreated retained ID", id, err)
		}
	}
}
