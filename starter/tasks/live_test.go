package tasks

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/telemetry"
	"github.com/redis/go-redis/v9"
)

// Each test owns only a random namespace on the isolated loopback Redis.
func livePair(t *testing.T) (*Tasks, *Tasks) {
	t.Helper()
	if os.Getenv("M16_TASKS_LIVE") != "1" {
		t.Skip("requires isolated loopback Redis")
	}
	prefix := "m16:" + rand.Text()
	open := func() *Tasks {
		c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:16379", MaxRetries: -1, ContextTimeoutEnabled: true})
		t.Cleanup(func() { c.Close() })
		s, err := New(c, prefix, telemetry.NewRecorder())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := open(), open()
	t.Cleanup(func() {
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		c := a.cfg.Redis
		keys, err := c.Keys(ctx, a.cfg.Prefix+"|*").Result()
		if err != nil {
			t.Error(err)
		} else if len(keys) > 0 {
			if err := c.Del(ctx, keys...).Err(); err != nil {
				t.Error(err)
			}
		}
	})
	return a, b
}

func background(t *testing.T, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("background exit: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("background did not stop")
		}
	})
}

func awaitDone(t *testing.T, s *Tasks, id, want string) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	for {
		r, err := s.producer.Lookup(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State == "done" {
			value, err := s.Result(ctx, id)
			if err != nil || value != want || r.Attempts != 1 {
				t.Fatalf("%s result %q attempts %d: %v", id, value, r.Attempts, err)
			}
			return
		}
		if r.State == "dead" {
			t.Fatalf("%s dead: %s", id, r.Reason)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestM16TasksLiveDelivery(t *testing.T) {
	sender, worker := livePair(t)
	ctx := t.Context()
	const id, value = "order-1", "已支付"
	req, cancel := context.WithTimeout(telemetry.With(ctx, telemetry.Meta{RequestID: "order-request"}), 3*time.Second)
	err := sender.Publish(req, id, value)
	cancel() // The worker must not inherit the request deadline or its cancellation.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Result(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before work: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := sender.Publish(ctx, id, value); err != nil {
				t.Error(err)
			}
			if err := sender.Publish(ctx, id, "other"); !errors.Is(err, ErrConflict) {
				t.Errorf("pending conflict: %v", err)
			}
		})
	}
	wg.Wait()
	background(t, worker.Work)
	awaitDone(t, sender, id, value)
	published := sender.rec.Snapshot().Spans[0]
	spans := worker.rec.Snapshot().Spans
	if len(spans) != 2 || published.Role != "producer" || spans[1].Role != "consumer" ||
		spans[1].ID != "order-request" || spans[1].Parent != published.Trace ||
		spans[0].Role != "redis" || spans[0].Parent != spans[1].Trace {
		t.Fatalf("producer %+v worker %+v", published, spans)
	}
	// Model a redelivery after a lost acknowledgment. A different body must
	// never overwrite the immutable result, even if the queue record expires.
	duplicate, _ := queue.NewMessage(id, jobName, value)
	if err := worker.handle(ctx, duplicate); err != nil {
		t.Fatal(err)
	}
	conflicting, _ := queue.NewMessage(id, jobName, "other")
	if err := worker.handle(ctx, conflicting); !errors.Is(err, queue.ErrPermanent) || !errors.Is(err, ErrConflict) {
		t.Fatalf("redelivery: %v", err)
	}
	c := sender.cfg.Redis
	if ttl, err := c.TTL(ctx, sender.resultKey(id)).Result(); err != nil || ttl != -1 {
		t.Fatalf("result TTL %v: %v", ttl, err)
	}
	if n, err := c.Del(ctx, sender.cfg.Prefix+"|job|"+id).Result(); err != nil || n != 1 {
		t.Fatalf("expire record: %d %v", n, err)
	}
	if err := sender.Publish(ctx, id, value); err != nil {
		t.Fatal(err)
	}
	if err := sender.Publish(ctx, id, "other"); !errors.Is(err, ErrConflict) {
		t.Fatalf("completed conflict: %v", err)
	}
	if _, err := sender.producer.Lookup(ctx, id); !errors.Is(err, redisjob.ErrNotFound) {
		t.Fatalf("recreated record: %v", err)
	}
	if v, err := sender.Result(ctx, id); v != value || err != nil {
		t.Fatalf("changed result: %q %v", v, err)
	}
}

func TestM16TasksLiveSchedule(t *testing.T) {
	a, b := livePair(t)
	ctx := t.Context()
	tick := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	id, err := a.runAt(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := b.runAt(ctx, tick); err != nil || again != id || b.rec.Snapshot().Calls != 0 {
		t.Fatalf("slot dispatched twice: %s %v", again, err)
	}
	once, err := a.ScheduleOnce(ctx, "0 0 1 1 *")
	if err != nil {
		t.Fatal(err)
	}
	background(t, b.Work)
	awaitDone(t, a, id, "scheduled")
	awaitDone(t, a, once, "scheduled")

	// Observe a future cron dispatch without assuming a particular wall-clock
	// second or interpreting an already completed manual dispatch as a pass.
	next := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	background(t, func(ctx context.Context) error { return a.Schedule(ctx, everySecond, false) })
	limit := time.Now().Add(6 * time.Second)
	for time.Now().Before(limit) {
		for !next.After(time.Now()) {
			id := slotID(next)
			if _, err := a.producer.Lookup(ctx, id); err == nil {
				awaitDone(t, a, id, "scheduled")
				return
			} else if !errors.Is(err, redisjob.ErrNotFound) {
				t.Fatal(err)
			}
			if time.Since(next) < time.Second {
				break
			}
			next = next.Add(time.Second)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("no scheduled job for a future second")
}
