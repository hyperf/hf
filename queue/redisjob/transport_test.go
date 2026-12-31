package redisjob_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/kafka"
	"github.com/hyperf/hf/queue/rabbit"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Observe real wire deliveries after the coordinator accepts each ticket.
// Publish a second copy through the same broker to reproduce a lost ACK.
type monitoredDriver struct {
	queue.Driver
	accepted chan queue.Message
}

func (d *monitoredDriver) Consume(ctx context.Context, h queue.Handler) error {
	return d.Driver.Consume(ctx, func(ctx context.Context, m queue.Message) error {
		if err := h(ctx, m); err != nil {
			return err
		}
		select {
		case d.accepted <- m:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

// Check broker state after Consume has finished the last acknowledgement.
func newProbeDriver(t *testing.T, ctx context.Context, c *redis.Client, kind, name string) (queue.Driver, func()) {
	t.Helper()
	switch kind {
	case "redis":
		d, err := redisstream.New(redisstream.Config{Client: c, Stream: name, Group: name, Idle: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		return d, func() {
			count, err := c.XLen(ctx, name).Result()
			if err != nil || count != 6 {
				t.Fatal("stream length", count, err)
			}
			pending, err := c.XPending(ctx, name, name).Result()
			if err != nil || pending.Count != 0 {
				t.Fatal("pending", pending, err)
			}
			t.Log("Redis Streams entries=6 pending=0")
		}
	case "rabbit":
		pw := os.Getenv("M4_RABBIT_PASSWORD")
		if len(pw) != 36 || os.Getenv("M4B_BROKER") != "rabbit" {
			t.Fatal("expected an isolated RabbitMQ lab")
		}
		cfg := rabbit.Config{URL: "amqp://hf4:" + pw + "@127.0.0.1:15672/", Queue: name}
		d, err := rabbit.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return d, func() {
			conn, err := amqp.Dial(cfg.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ch, err := conn.Channel()
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			stats, err := ch.QueueInspect(name)
			if err != nil || stats.Messages != 0 || stats.Consumers != 0 {
				t.Fatal("queue", stats, err)
			}
			t.Logf("RabbitMQ %v ready=0 consumers=0", conn.Properties["version"])
		}
	case "kafka":
		log, err := os.ReadFile(os.Getenv("KAFKA_TEST_LOG"))
		if err != nil || os.Getenv("M4B_BROKER") != "kafka" || !bytes.Contains(log, []byte("Kafka version: 3.9.1")) {
			t.Fatal("expected the isolated Kafka 3.9.1 lab")
		}
		const addr = "127.0.0.1:19092"
		client, err := kgo.NewClient(kgo.SeedBrokers(addr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		admin := kadm.NewClient(client)
		topic, err := admin.CreateTopic(ctx, 1, 1, nil, name)
		if err != nil || topic.Err != nil {
			t.Fatal(err, topic.Err)
		}
		d, err := kafka.New(kafka.Config{Brokers: []string{addr}, Topic: name, Group: name})
		if err != nil {
			t.Fatal(err)
		}
		return d, func() {
			offsets, err := admin.FetchOffsets(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			off, ok := offsets.Lookup(name, 0)
			if !ok || off.Err != nil || off.At != 6 {
				t.Fatal("committed offset", off)
			}
			t.Log("Kafka 3.9.1 partition=0 committed=6")
		}
	default:
		t.Fatal("expected redis, rabbit or kafka")
	}
	return nil, nil
}

func TestLiveTransport(t *testing.T) {
	kind := os.Getenv("M12_DRIVER")
	if kind == "" {
		t.Skip("run .github/checks/messaging/jobs-brokers.sh")
	}
	addr := os.Getenv("HF_M12_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:16379"
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatal("expected an isolated loopback Redis")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	c := redis.NewClient(&redis.Options{Addr: addr})
	defer c.Close()
	if err := c.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	name := "hf12-" + rand.Text()
	driver, check := newProbeDriver(t, ctx, c, kind, name)
	d := &monitoredDriver{Driver: driver, accepted: make(chan queue.Message, 1)}
	defer d.Close()
	var mu sync.Mutex
	var calls []string
	var retryAt time.Time
	const backoff = 150 * time.Millisecond
	handler := func(ctx context.Context, m queue.Message) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, fmt.Sprintf("%s/%d", m.ID, m.Generation))
		if m.Name != "order.report" || string(m.Payload) != `{"title":"深圳"}` {
			return queue.Permanent(errors.New("wrong business payload"))
		}
		if m.ID == "retry" && len(calls) == 1 {
			retryAt = time.Now().Add(backoff)
			return errors.New("retryable")
		}
		if m.ID == "park" && m.Generation == 0 {
			return queue.Permanent(errors.New("permanent"))
		}
		return ctx.Err()
	}
	q, err := redisjob.New(redisjob.Config{
		Redis: c, Prefix: name, Driver: d, Handler: handler,
		Attempts: 3, Timeout: 3 * time.Second, Backoff: backoff,
		Lease: 5 * time.Second, Retention: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}

	run, stop := context.WithCancel(ctx)
	exited := make(chan struct{})
	var consumeErr error
	go func() { defer close(exited); consumeErr = q.Consume(run) }()
	defer func() { stop(); <-exited }()
	message := func(id string) queue.Message {
		m, err := queue.NewMessage(id, "order.report", map[string]string{"title": "深圳"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	wait := func() queue.Message {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-exited:
			t.Fatal("early consumer exit", consumeErr)
		case m := <-d.accepted:
			return m
		}
		return queue.Message{}
	}
	pump := func(earliest time.Time) queue.Message {
		t.Helper()
		for {
			n, err := q.Pump(ctx, 1)
			if err != nil {
				t.Fatal("pump", err)
			}
			if n == 1 {
				if time.Now().Add(3 * time.Millisecond).Before(earliest) {
					t.Fatal("early publication")
				}
				return wait()
			}
			if n != 0 {
				t.Fatal("unexpected pump size", n)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-exited:
				t.Fatal("early consumer exit", consumeErr)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	assertState := func(id, want string, generation uint64, attempts int) {
		t.Helper()
		r, err := q.Lookup(ctx, id)
		if err != nil || r.State != want || r.Message.Generation != generation || r.Message.ID != id || r.Attempts != attempts {
			t.Fatalf("%s: state=%s generation=%d attempts=%d err=%v", id, r.State, r.Message.Generation, r.Attempts, err)
		}
	}
	duplicate := func(m queue.Message) {
		t.Helper()
		if err := d.Publish(ctx, m); err != nil {
			t.Fatal(err)
		}
		if repeated := wait(); repeated.ID != m.ID || !bytes.Equal(repeated.Payload, m.Payload) {
			t.Fatal("duplicate ticket mismatch")
		}
	}

	delay := 300 * time.Millisecond
	notBefore := time.Now().Add(delay)
	for range 2 {
		if err := q.Dispatch(ctx, message("retry"), delay); err != nil {
			t.Fatal(err)
		}
	}
	assertState("retry", "scheduled", 0, 0)
	pump(notBefore)
	assertState("retry", "scheduled", 0, 1)
	mu.Lock()
	earliestRetry := retryAt
	mu.Unlock()
	if earliestRetry.IsZero() {
		t.Fatal("missing failed attempt")
	}
	last := pump(earliestRetry)
	assertState("retry", "done", 0, 2)
	duplicate(last)
	assertState("retry", "done", 0, 2)
	if err := q.Dispatch(ctx, message("park"), 0); err != nil {
		t.Fatal(err)
	}
	old := pump(time.Time{})
	assertState("park", "dead", 0, 1)
	if err := q.Replay(ctx, "park"); err != nil {
		t.Fatal(err)
	}
	assertState("park", "scheduled", 1, 0)
	duplicate(old)
	assertState("park", "scheduled", 1, 0)
	pump(time.Time{})
	assertState("park", "done", 1, 1)
	if n, err := q.Pump(ctx, 1); err != nil || n != 0 {
		t.Fatal("leftover work", n, err)
	}
	stop()
	<-exited
	if !errors.Is(consumeErr, context.Canceled) {
		t.Fatal("consumer shutdown", consumeErr)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	check()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"retry/0", "retry/0", "park/0", "park/1"}) {
		t.Fatal("callbacks", calls)
	}
	t.Logf("transport=%s verified delay, retry, dead letter, replay and stale tickets: deliveries=6 calls=%v", kind, calls)
}
