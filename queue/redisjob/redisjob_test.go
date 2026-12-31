package redisjob_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/reliable"
	"github.com/redis/go-redis/v9"
)

func TestJobCompatibility(t *testing.T) {
	if redisjob.ErrConflict != reliable.ErrConflict || redisjob.ErrNotFound != reliable.ErrNotFound || redisjob.ErrLeaseLost != reliable.ErrLeaseLost {
		t.Fatal("job errors must retain their identities")
	}
	cause := errors.New("busy")
	if !errors.Is(redisjob.RetryAfter(cause, time.Second), cause) || redisjob.RetryAfter(cause, 0) != cause {
		t.Fatal("lost retry cause")
	}
	var cfg reliable.Config = redisjob.Config{
		Redis: &redis.Client{}, Prefix: "test",
		Timeout: time.Second, Lease: 2 * time.Second, Retention: time.Minute,
	}.WithHyperfRetries(2)
	var q *reliable.Queue
	q, err := redisjob.New(cfg)
	if err != nil || q == nil || cfg.Attempts != 3 {
		t.Fatalf("producer: %v, attempts %d", err, cfg.Attempts)
	}
}

// ticketDriver retains the last ticket so both consumers see the same delivery.
type ticketDriver struct{ last queue.Message }

func (d *ticketDriver) Publish(_ context.Context, m queue.Message) error {
	d.last = m
	return nil
}

func (d *ticketDriver) Consume(ctx context.Context, h queue.Handler) error {
	return h(ctx, d.last)
}

func (d *ticketDriver) Close() error { return nil }

func TestLiveReliableImports(t *testing.T) {
	if os.Getenv("M12_REDIS") != "1" {
		t.Skip("needs isolated Redis")
	}
	addr := os.Getenv("HF_M12_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:16379"
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, ContextTimeoutEnabled: true})
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	prefix := "test:" + rand.Text()
	msg, err := queue.NewMessage("first", "save", "original")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := client.Del(cleanup, prefix+"|job|"+msg.ID, prefix+"|due", prefix+"|dead").Err(); err != nil {
			t.Error(err)
		}
	}()

	calls := 0
	cfg := redisjob.Config{
		Redis: client, Prefix: prefix, Driver: &ticketDriver{},
		Attempts: 2, Timeout: time.Second, Lease: 5 * time.Second, Retention: time.Minute,
		Handler: func(_ context.Context, m queue.Message) error {
			calls++
			if m.ID != msg.ID || m.Name != msg.Name || string(m.Payload) != string(msg.Payload) {
				t.Errorf("unexpected job: %+v", m)
			}
			return nil
		},
	}
	old, err := reliable.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	current, err := redisjob.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Publish(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if n, err := current.Pump(ctx, 1); err != nil || n != 1 {
		t.Fatalf("sent %d tickets: %v", n, err)
	}
	if err := current.Consume(ctx); err != nil {
		t.Fatal(err)
	}
	if err := old.Consume(ctx); err != nil {
		t.Fatal(err)
	}
	if err := current.Publish(ctx, msg); err != nil {
		t.Fatal(err)
	}
	var record redisjob.Record
	record, err = old.Lookup(ctx, msg.ID)
	if err != nil || calls != 1 || record.Attempts != 1 || record.State != "done" {
		t.Fatalf("record %+v, calls %d: %v", record, calls, err)
	}
	var stats reliable.Stats
	stats, err = current.Stats(ctx)
	if err != nil || stats != (redisjob.Stats{}) {
		t.Fatalf("unexpected remaining work %+v: %v", stats, err)
	}
}
