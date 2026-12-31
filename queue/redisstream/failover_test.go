package redisstream

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/redis/go-redis/v9"
)

// The test binary runs in its own network namespace. Only kill processes
// launched here, never send SHUTDOWN or force a promotion through Redis.
func TestM37SentinelFailover(t *testing.T) {
	if os.Getenv("M37_SENTINEL") != "1" {
		t.Skip("run .github/checks/messaging/redis-sentinel.sh for an isolated Redis network")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	await := func(label string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatal(label, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	password := rand.Text()
	start := func(port, settings string, args ...string) *os.Process {
		t.Helper()
		dir := t.TempDir()
		conf := fmt.Sprintf("loglevel warning\nbind 127.0.0.1\nport %s\ndir %s\nrequirepass %s\n%s\n", port, dir, password, settings)
		path := dir + "/redis.conf"
		check(os.WriteFile(path, []byte(conf), 0600))
		cmd := exec.Command("redis-server", append([]string{path}, args...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		check(cmd.Start())
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
		})
		return cmd.Process
	}
	options := func(port string) *redis.Options {
		return &redis.Options{Addr: "127.0.0.1:" + port, Password: password, Protocol: 2, MaxRetries: -1}
	}
	const master = "m37"
	settings := "save \"\"\nrepl-diskless-sync-delay 0\nmasterauth " + password
	primary := start("18379", settings)
	start("18380", settings+"\nreplicaof 127.0.0.1 18379")
	replica := redis.NewClient(options("18380"))
	defer replica.Close()
	await("replication link", func() bool {
		info, err := replica.Info(ctx, "replication").Result()
		return err == nil && strings.Contains(info, "master_link_status:up")
	})

	var sentinels []*redis.SentinelClient
	var addresses []string
	for _, port := range []string{"28379", "28380", "28381"} {
		start(port, "sentinel monitor m37 127.0.0.1 18379 2\nsentinel auth-pass m37 "+password+
			"\nsentinel down-after-milliseconds m37 2500\nsentinel failover-timeout m37 15000", "--sentinel")
		opts := options(port)
		s := redis.NewSentinelClient(opts)
		defer s.Close()
		sentinels = append(sentinels, s)
		addresses = append(addresses, opts.Addr)
	}
	await("three Sentinel peers with quorum two", func() bool {
		for _, s := range sentinels {
			view, err := s.Master(ctx, master).Result()
			if err != nil || view["port"] != "18379" || view["quorum"] != "2" || view["num-other-sentinels"] != "2" ||
				view["num-slaves"] != "1" || s.CkQuorum(ctx, master).Err() != nil {
				return false
			}
		}
		return true
	})
	client := redis.NewFailoverClient(&redis.FailoverOptions{
		MasterName: master, SentinelAddrs: addresses, Password: password, SentinelPassword: password,
		Protocol: 2, MaxRetries: -1,
	})
	defer client.Close()
	cfg := Config{Client: client, Stream: "invoices", Group: "billing", Idle: time.Second}
	d, err := NewExclusive(cfg)
	check(err)
	defer d.Close()
	msg, err := queue.NewMessage("invoice-42", "invoice", 75)
	check(err)
	business := 0
	jobs := redisjob.Config{
		Redis: client, Driver: d, Prefix: "ledger", Attempts: 2,
		Timeout: 3 * time.Second, Lease: 5 * time.Second, Retention: 2 * time.Minute,
		Handler: func(work context.Context, m queue.Message) error {
			business++
			if m.ID != msg.ID || m.Name != msg.Name || string(m.Payload) != "75" {
				return queue.ErrInvalid
			}
			// Deliberately non-idempotent so replay would be observable.
			return client.Incr(work, m.ID).Err()
		},
	}
	q, err := redisjob.New(jobs)
	check(err)
	jobs.Redis, jobs.Handler, jobs.Driver = replica, nil, nil
	observer, err := redisjob.New(jobs)
	check(err)
	check(q.Publish(ctx, msg))
	if sent, err := q.Pump(ctx, 1); err != nil || sent != 1 {
		t.Fatalf("publish: sent=%d err=%v", sent, err)
	}
	pending := func(c *redis.Client) (redis.XPendingExt, bool) {
		rows, err := c.XPendingExt(ctx, &redis.XPendingExtArgs{Stream: cfg.Stream, Group: cfg.Group, Start: "-", End: "+", Count: 2}).Result()
		if err != nil || len(rows) != 1 {
			return redis.XPendingExt{}, false
		}
		return rows[0], true
	}
	var previous redis.XPendingExt
	calls := 0
	err = d.Consume(ctx, func(work context.Context, got queue.Message) error {
		calls++
		p, ok := pending(client)
		if !ok || got.ID != msg.ID || p.Consumer == "" {
			return errors.New("initial delivery missing")
		}
		previous = p
		check(q.Handle(work, got))
		await("replicated pending delivery and completed job", func() bool {
			row, ok := pending(replica)
			state, err := observer.Lookup(ctx, msg.ID)
			writes, readErr := replica.Get(ctx, msg.ID).Int()
			return ok && row.ID == p.ID && row.Consumer == p.Consumer &&
				err == nil && state.State == "done" && state.Attempts == 1 && readErr == nil && writes == 1
		})
		check(work.Err())
		t.Logf("quorum 2/3 ready, pending %s and completed job replicated, killing the primary before ACK", p.ID)
		check(primary.Kill())
		<-work.Done()
		if !errors.Is(context.Cause(work), ErrLost) {
			t.Fatalf("unexpected cancellation: %v", context.Cause(work))
		}
		return context.Cause(work)
	})
	if !errors.Is(err, ErrLost) || calls != 1 {
		t.Fatalf("lease loss: calls=%d err=%v", calls, err)
	}
	await("automatic election and client rediscovery", func() bool {
		for _, s := range sentinels {
			view, err := s.Master(ctx, master).Result()
			if err != nil || view["port"] != "18380" || view["config-epoch"] == "" || view["config-epoch"] == "0" {
				return false
			}
		}
		info, err := client.Info(ctx, "server", "replication").Result()
		return err == nil && strings.Contains(info, "tcp_port:18380\r\n") && strings.Contains(info, "role:master\r\n")
	})
	await("replicated lease expired", func() bool {
		row, ok := pending(client)
		return ok && row.ID == previous.ID && row.Consumer == previous.Consumer && row.Idle >= cfg.Idle
	})
	refuseStale := func() {
		t.Helper()
		for _, op := range []string{"renew", "ack"} {
			if err := d.action(ctx, previous.Consumer, previous.ID, op); !errors.Is(err, ErrLost) {
				t.Fatalf("stale %s: %v", op, err)
			}
		}
	}
	refuseStale()
	// Explicit recovery after the old handler observed cancellation. Never
	// republish the message or repeat a write on a transport error.
	run, stop := context.WithCancel(ctx)
	defer stop()
	err = d.Consume(run, func(work context.Context, got queue.Message) error {
		calls++
		row, ok := pending(client)
		if !ok || row.ID != previous.ID || row.Consumer == previous.Consumer || got.ID != msg.ID {
			return errors.New("missing takeover")
		}
		refuseStale()
		check(q.Handle(work, got))
		stop()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatalf("recovery: calls=%d err=%v", calls, err)
	}
	state, err := q.Lookup(ctx, msg.ID)
	check(err)
	if state.State != "done" || state.Attempts != 1 || business != 1 {
		t.Fatalf("recovered state=%s attempts=%d business calls=%d", state.State, state.Attempts, business)
	}
	writes, err := replica.Get(ctx, msg.ID).Int()
	check(err)
	left, err := replica.XPending(ctx, cfg.Stream, cfg.Group).Result()
	check(err)
	n, err := replica.XLen(ctx, cfg.Stream).Result()
	check(err)
	if writes != 1 || left.Count != 0 || n != 0 {
		t.Fatalf("writes=%d pending=%d stream=%d", writes, left.Count, n)
	}
	t.Log("automatic 18379 -> 18380, stale renewal/ACK refused before and after takeover, deliveries=2 business=1 writes=1 pending=0 stream=0")
}
