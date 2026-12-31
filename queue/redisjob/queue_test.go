package redisjob

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/redis/go-redis/v9"
)

type transport struct {
	send func(context.Context, queue.Message) error
	read func(context.Context, queue.Handler) error
}

func (d transport) Publish(c context.Context, m queue.Message) error { return d.send(c, m) }
func (d transport) Consume(c context.Context, h queue.Handler) error { return d.read(c, h) }
func (d transport) Close() error                                     { return nil }

func options() Config {
	return Config{Redis: &redis.Client{}, Prefix: "m12-test", Attempts: 3, Timeout: time.Second, Lease: 2 * time.Second, Retention: time.Hour}
}

func TestReliableConfig(t *testing.T) {
	cfg := options()
	for _, edit := range []func(*Config){
		func(c *Config) { c.Prefix = "a|job|b" }, func(c *Config) { c.Redis = nil },
		func(c *Config) { c.Lease = c.Timeout }, func(c *Config) { c.Timeout = 0 },
		func(c *Config) { c.Retention = 0 }, func(c *Config) { c.Backoff = time.Microsecond },
		func(c *Config) { c.RetryDelays = []time.Duration{-1} }, func(c *Config) { c.Attempts = 0 },
		func(c *Config) { c.Driver = transport{} }, func(c *Config) { *c = c.WithHyperfRetries(-1) },
		func(c *Config) { *c = c.WithHyperfRetries(10000) },
	} {
		c := cfg
		edit(&c)
		if _, e := New(c); e == nil {
			t.Fatal("bad configuration accepted")
		}
	}
	if attempts := cfg.WithHyperfRetries(1).Attempts; attempts != 2 {
		t.Fatalf("one retry should allow two attempts, got %d", attempts)
	}
	q, e := New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	if _, e = q.Pump(ctx, 1); !errors.Is(e, errProducer) {
		t.Fatal(e)
	}
	if !errors.Is(q.Consume(ctx), errProducer) || !errors.Is(q.Handle(ctx, queue.Message{}), errProducer) {
		t.Fatal("producer started work")
	}
	cfg.Prefix += ":job:branch"
	other, _ := New(cfg)
	if q.key("branch:job:x") == other.key("x") || q.key("branch:due") == other.due {
		t.Fatal("key collision")
	}
	msg, _ := queue.NewMessage("id", "job", 1)
	if _, _, err := q.PublishIfNoResult(ctx, msg, ""); !errors.Is(err, queue.ErrInvalid) {
		t.Fatal("empty result key", err)
	}
	for _, d := range []time.Duration{-time.Second, time.Nanosecond} {
		if !errors.Is(q.Dispatch(ctx, msg, d), queue.ErrInvalid) {
			t.Fatal(d)
		}
	}
	msg.Generation = 1
	if !errors.Is(q.Publish(ctx, msg), queue.ErrInvalid) {
		t.Fatal("initial generation")
	}
	cfg.Handler = func(context.Context, queue.Message) error { return nil }
	cfg.Driver = transport{}
	q, _ = New(cfg)
	if _, e = q.Pump(ctx, 1001); e == nil {
		t.Fatal("unbounded batch")
	}
	if _, e = q.Dead(ctx, 0); e == nil {
		t.Fatal("unbounded dead letter query")
	}
	if !errors.Is(q.Handle(ctx, msg), queue.ErrInvalid) {
		t.Fatal("foreign message accepted")
	}
	if e = q.Run(ctx, 0, 1); e == nil {
		t.Fatal("invalid interval")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	for _, call := range []func() error{
		func() error { _, e := q.Pump(canceled, 10); return e },
		func() error { _, e := q.Lookup(canceled, "id"); return e },
		func() error { msg.Generation = 0; return q.Publish(canceled, msg) },
	} {
		if !errors.Is(call(), context.Canceled) {
			t.Fatal("canceled request")
		}
	}
}

func TestReliableAttempt(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{{nil, "done"}, {queue.Permanent(errors.New("secret")), "permanent"}, {context.DeadlineExceeded, "timeout"}, {errors.New("unknown"), "retry"}} {
		if got, _ := one(t.Context(), func(context.Context, queue.Message) error { return tc.err }, queue.Message{}); got != tc.want {
			t.Fatal(got)
		}
	}
	if got, _ := one(t.Context(), func(context.Context, queue.Message) error { panic("private") }, queue.Message{}); got != "panic" {
		t.Fatal("panic escaped")
	}
	var calls int
	if retryDelay([]int64{1, 2, 5}, 4) != 5 || retryDelay([]int64{1, 2, 5}, 1) != 1 {
		t.Fatal("delay selection")
	}
	for _, fail := range []func(){func() { panic("private") }, runtime.Goexit} {
		cfg := options()
		cfg.Handler = func(context.Context, queue.Message) error { return nil }
		cfg.Driver = transport{read: func(context.Context, queue.Handler) error { calls++; fail(); return nil }}
		q, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err = q.Run(ctx, time.Millisecond, 10); err == nil {
			t.Fatal("driver exited silently")
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestHyperfRetry(t *testing.T) {
	if os.Getenv("M12_PHP") != "1" {
		t.Skip("requires Hyperf")
	}
	home := os.Getenv("HYPERF_PHP_HOME")
	if !filepath.IsAbs(home) {
		t.Fatal("missing PHP home")
	}
	raw, err := exec.CommandContext(t.Context(), filepath.Join(home, "bin", "php"), "-d", "swoole.use_shortname=Off", "testdata/retry.php").CombinedOutput()
	var refs []struct {
		Max, Executions int
		Delays          []int64
	}
	if err != nil || json.Unmarshal(raw, &refs) != nil || len(refs) != 4 {
		t.Fatal(err, string(raw))
	}
	for i, tc := range []struct {
		n       int
		seconds []int
	}{{0, []int{5}}, {1, []int{2}}, {4, []int{1, 5, 10}}, {3, nil}} {
		var ds []time.Duration
		for _, v := range tc.seconds {
			ds = append(ds, time.Duration(v)*time.Second)
		}
		q, err := New(options().WithHyperfRetries(tc.n, ds...))
		if err != nil {
			t.Fatal(err)
		}
		var delays, actual []int64
		if json.Unmarshal([]byte(q.delays), &delays) != nil {
			t.Fatal(q.delays)
		}
		for n := 1; n < q.cfg.Attempts; n++ {
			actual = append(actual, retryDelay(delays, n)/1000)
		}
		ref := refs[i]
		if ref.Max != tc.n || ref.Executions != q.cfg.Attempts || !slices.Equal(actual, ref.Delays) {
			t.Fatal(ref, actual)
		}
		t.Logf("Hyperf maxAttempts=%d -> Go executions=%d, retry seconds=%v", tc.n, q.cfg.Attempts, actual)
	}
}

func TestRunReportsConsumerCleanup(t *testing.T) {
	pump, retire := errors.New("Redis unavailable"), errors.New("consumer not retired")
	cfg := options()
	cfg.Redis = redis.NewClient(&redis.Options{MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) { return nil, pump }})
	defer cfg.Redis.Close()
	cfg.Handler = func(context.Context, queue.Message) error { return nil }
	cfg.Driver = transport{read: func(ctx context.Context, _ queue.Handler) error {
		<-ctx.Done()
		return errors.Join(ctx.Err(), retire)
	}}
	q, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := q.Run(ctx, time.Second, 1); !errors.Is(err, pump) || !errors.Is(err, retire) {
		t.Fatal("missing pump or consumer cleanup error", err)
	}
}
