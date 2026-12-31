package redisjob

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/redis/go-redis/v9"
)

// These fault tests use actual Redis state and a controlled broker boundary.
// See transport_test.go for real broker consumption.
func liveOptions(t *testing.T) Config {
	t.Helper()
	if os.Getenv("M12_REDIS") != "1" {
		t.Skip("needs isolated Redis")
	}
	addr := os.Getenv("HF_M12_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:16379"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	c := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, ContextTimeoutEnabled: true})
	prefix := "test:" + rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		keys, err := c.Keys(ctx, prefix+"|*").Result()
		if err != nil {
			t.Error(err)
		} else if len(keys) > 0 {
			if err = c.Del(ctx, keys...).Err(); err != nil {
				t.Error(err)
			}
		}
		c.Close()
	})
	return Config{Redis: c, Prefix: prefix, Timeout: 100 * time.Millisecond, Lease: 500 * time.Millisecond, Retention: time.Minute, Attempts: 3, Backoff: time.Millisecond}
}

func makeQ(t *testing.T, cfg Config) *Queue {
	t.Helper()
	q, e := New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	return q
}

func TestLiveReliableRace(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	msg, _ := queue.NewMessage("same", "test", "original")
	sent := make(chan queue.Message, 32)
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error { sent <- m; return nil }}
	var calls atomic.Int32
	cfg.Handler = func(_ context.Context, m queue.Message) error { calls.Add(1); m.Payload[0] = 'X'; return nil }
	cfg.Lease = 3 * time.Second
	q := makeQ(t, cfg)
	race := func(fn func() error) {
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if e := fn(); e != nil {
					t.Error(e)
				}
			})
		}
		wg.Wait()
	}
	race(func() error { return q.Publish(ctx, msg) })
	conflict, _ := queue.NewMessage("same", "test", "changed")
	if !errors.Is(q.Publish(ctx, conflict), ErrConflict) {
		t.Fatal("different payload accepted")
	}
	race(func() error { _, err := q.Pump(ctx, 1); return err })
	if len(sent) != 1 {
		t.Fatal(len(sent))
	}
	ticket := <-sent
	race(func() error { return q.Handle(ctx, ticket) })
	if err := q.Publish(ctx, msg); err != nil {
		t.Fatal(err)
	}
	r, err := q.Lookup(ctx, msg.ID)
	if err != nil || calls.Load() != 1 || r.Attempts != 1 || r.State != "done" || string(r.Message.Payload) != string(msg.Payload) {
		t.Fatal(r, err, calls.Load())
	}
	if stats, err := q.Stats(ctx); err != nil || stats != (Stats{}) {
		t.Fatal("unexpected work after duplicate delivery", stats, err)
	}
	if !errors.Is(q.Replay(ctx, msg.ID), ErrConflict) {
		t.Fatal("replayed completed message")
	}
	if !errors.Is(q.Replay(ctx, "unknown"), ErrNotFound) {
		t.Fatal("missing message")
	}
	t.Log("16 dispatchers, pumpers and consumers: 1 publish, 1 handler, body conflict rejected")
}

func TestLiveReliableConfirmation(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	var first queue.Message
	var calls int
	var q *Queue
	missing := errors.New("confirmation lost")
	cfg.Driver = transport{send: func(c context.Context, m queue.Message) error {
		if first.ID == "" {
			first = m
			return missing
		}
		if string(first.Payload) != string(m.Payload) {
			t.Fatal("late broker receipt invalidated")
		}
		// Consumer wins the race against the new publisher's confirmation.
		return q.Handle(c, first)
	}}
	cfg.Handler = func(context.Context, queue.Message) error { calls++; return nil }
	cfg.Retention = cfg.Lease
	q = makeQ(t, cfg)
	m, _ := queue.NewMessage("id", "job", 1)
	if e := q.Publish(ctx, m); e != nil {
		t.Fatal(e)
	}
	if n, err := q.Pump(ctx, 1); n != 0 || !errors.Is(err, missing) {
		t.Fatal(n, err)
	}
	r, err := q.Lookup(ctx, m.ID)
	if err != nil || r.State != "publishing" || r.Attempts != 0 {
		t.Fatal(r, err)
	}
	time.Sleep(cfg.Lease + 40*time.Millisecond)
	if n, err := q.Pump(ctx, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	r, err = q.Lookup(ctx, m.ID)
	if err != nil || r.State != "done" || r.Attempts != 1 || calls != 1 {
		t.Fatal(r, err)
	}
	time.Sleep(cfg.Retention + 40*time.Millisecond)
	if _, err = q.Lookup(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err = q.Publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err = q.Handle(ctx, first); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	t.Log("unknown publish outcome recovered, late confirm preserved done, expired receipt fenced")
}

func TestLiveReliableOwnership(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	var captured queue.Message
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error { captured = m; return nil }}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	cfg.Handler = func(context.Context, queue.Message) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return queue.Permanent(errors.New("stale"))
		}
		return nil
	}
	q := makeQ(t, cfg)
	m, _ := queue.NewMessage("id", "job", 1)
	if err := q.Publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	if n, e := q.Pump(ctx, 1); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	previous := captured
	stopped := make(chan error, 1)
	go func() { stopped <- q.Handle(ctx, previous) }()
	select {
	case <-started:
	case err := <-stopped:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("never started")
	}
	time.Sleep(cfg.Lease + 40*time.Millisecond)
	n, e := q.Pump(ctx, 1)
	if e == nil {
		e = q.Handle(ctx, captured)
	}
	close(release)
	if err := <-stopped; !errors.Is(err, ErrLeaseLost) || n != 1 || e != nil {
		t.Fatal(n, e, err)
	}
	r, e := q.Lookup(ctx, "id")
	if e != nil || r.State != "done" || r.Attempts != 2 || calls.Load() != 2 {
		t.Fatal(r, e)
	}
	t.Log("late failed owner could not overwrite successor completion")
}

func TestLiveReliableFailures(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	var ticket queue.Message
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error { ticket = m; return nil }}
	cfg.Handler = func(ctx context.Context, m queue.Message) error {
		switch m.ID {
		case "goexit":
			runtime.Goexit()
		case "panic":
			panic("hidden")
		case "timeout":
			<-ctx.Done()
			return ctx.Err()
		}
		return errors.New("do not store this message")
	}
	cfg.Attempts = 1
	q := makeQ(t, cfg)
	for _, id := range []string{"goexit", "panic", "timeout", "retry"} {
		m, _ := queue.NewMessage(id, "job", 1)
		if e := q.Publish(ctx, m); e != nil {
			t.Fatal(e)
		}
		if n, e := q.Pump(ctx, 1); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		if e := q.Handle(ctx, ticket); e != nil {
			t.Fatal(e)
		}
		r, e := q.Lookup(ctx, id)
		if e != nil || r.State != "dead" || r.Reason != id || r.Attempts != 1 {
			t.Fatal(id, r, e)
		}
	}
	if ids, e := q.Dead(ctx, 10); e != nil || len(ids) != 4 {
		t.Fatal(ids, e)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			err := q.Replay(ctx, "panic")
			if err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ids, e := q.Dead(ctx, 10); e != nil || len(ids) != 3 || won.Load() != 1 {
		t.Fatal(ids, e, won.Load())
	}
	t.Log("timeout, panic, Goexit and exhaustion parked; 12 concurrent replays accepted one generation")
}

func TestLiveReliableRestart(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	cfg.Attempts = 2
	cfg.RetryDelays = []time.Duration{400 * time.Millisecond}
	producer := makeQ(t, cfg)
	cfg.RetryDelays[0] = 0
	m, _ := queue.NewMessage("id", "mail", 7)
	if err := producer.Publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	// A new process has a different default policy. Accepted jobs keep the
	// original schedule and attempt ceiling throughout a deployment.
	cfg.Attempts = 1
	var ticket queue.Message
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error { ticket = m; return nil }}
	cfg.Handler = func(context.Context, queue.Message) error { return errors.New("retry") }
	run := func(q *Queue) {
		t.Helper()
		if n, err := q.Pump(ctx, 1); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if err := q.Handle(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	run(makeQ(t, cfg))
	next := makeQ(t, cfg)
	if n, e := next.Pump(ctx, 1); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	if r, e := next.Lookup(ctx, m.ID); e != nil || r.Attempts != 1 || r.State != "scheduled" {
		t.Fatal(r, e)
	}
	time.Sleep(450 * time.Millisecond)
	run(next)
	if r, e := next.Lookup(ctx, m.ID); e != nil || r.Attempts != 2 || r.State != "dead" {
		t.Fatal(r, e)
	}
	t.Log("original delay and two-attempt ceiling survived replacement by a one-attempt worker")
}
