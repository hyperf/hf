package redisjob_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/redis/go-redis/v9"
)

const crashChild = "HF_M12_CRASH_CHILD"
const crashCode = 73

func TestLiveJobCrash(t *testing.T) {
	if os.Getenv("M12_REDIS") != "1" {
		t.Skip("requires an isolated Redis")
	}
	addr := os.Getenv("HF_M12_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:16379"
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatal("expected a loopback Redis")
	}
	if prefix := os.Getenv(crashChild); prefix != "" {
		if !strings.HasPrefix(prefix, "hf12-crash-") {
			t.Fatal("invalid child prefix")
		}
		crashCase(t, addr, prefix, 0)
		return
	}
	t.Run("recover", func(t *testing.T) { crashCase(t, addr, "hf12-crash-"+rand.Text(), 2) })
	t.Run("exhausted", func(t *testing.T) { crashCase(t, addr, "hf12-crash-"+rand.Text(), 1) })
}

// The child exits without unwinding defers, returning to Queue.Handle or
// acknowledging its Stream item. The parent uses a different Redis client.
func crashCase(t *testing.T, addr, prefix string, budget int) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	c := redis.NewClient(&redis.Options{Addr: addr})
	defer c.Close()
	d, err := redisstream.New(redisstream.Config{Client: c, Stream: prefix, Group: prefix, Idle: 250 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const id = "invoice-7"
	effect := prefix + ":effect:" + id
	calls := 0
	child := budget == 0
	handler := func(ctx context.Context, m queue.Message) error {
		calls++
		if m.ID != id || m.Name != "invoice" || m.Generation != 0 || string(m.Payload) != `"深圳"` {
			return queue.Permanent(errors.New("unexpected invoice"))
		}
		owner := "peer"
		if child {
			owner = "child"
		}
		fresh, err := c.SetNX(ctx, effect, owner, time.Minute).Result()
		if err != nil {
			return err
		}
		if child && fresh {
			// A real business write succeeded; neither completion nor ACK did.
			os.Exit(crashCode)
		}
		if fresh || child {
			return queue.Permanent(errors.New("unexpected effect owner"))
		}
		return nil
	}
	q, err := redisjob.New(redisjob.Config{
		Redis: c, Prefix: prefix, Driver: d, Handler: handler, Attempts: max(1, budget),
		Timeout: 600 * time.Millisecond, Lease: 900 * time.Millisecond, Retention: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if child {
		t.Fatalf("child returned instead of exiting: %v", q.Consume(ctx))
	}
	m, err := queue.NewMessage(id, "invoice", "深圳")
	if err != nil {
		t.Fatal(err)
	}
	if err = q.Publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Pump(ctx, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLiveJobCrash$", "-test.count=1")
	cmd.Env = append(os.Environ(), crashChild+"="+prefix)
	output, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != crashCode {
		t.Fatalf("child: %v %s", err, output)
	}

	verify := func(wantPending int64) {
		t.Helper()
		owner, err := c.Get(ctx, effect).Result()
		if err != nil || owner != "child" {
			t.Fatal("business effect", owner, err)
		}
		p, err := c.XPending(ctx, prefix, prefix).Result()
		if err != nil || p.Count != wantPending {
			t.Fatal("pending", p, err)
		}
	}
	lookup := func() redisjob.Record {
		t.Helper()
		row, err := q.Lookup(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	verify(1)
	row := lookup()
	if row.State != "running" || row.Attempts != 1 {
		t.Fatal(row)
	}
	t.Log("child exited after SETNX; pending=1")
	items, err := c.XRangeN(ctx, prefix, "-", "+", 1).Result()
	if err != nil || len(items) != 1 {
		t.Fatal("original ticket", err)
	}
	raw, _ := items[0].Values["message"].(string)
	old, err := queue.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}

	// Let the server clock determine lease expiry. No state is edited by the test.
	sent := 0
	for row.State == "running" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
		n, err := q.Pump(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		sent += n
		row = lookup()
	}
	if sent != budget-1 {
		t.Fatal("republished", sent, row)
	}
	// A peer reclaims the unacknowledged ticket via XAUTOCLAIM. Even after
	// another ticket is issued, the former owner cannot activate new work.
	consume, stop := context.WithCancel(ctx)
	defer stop()
	receipts, stale := 0, 0
	err = d.Consume(consume, func(c context.Context, ticket queue.Message) error {
		before := calls
		if err := q.Handle(c, ticket); err != nil {
			return err
		}
		if bytes.Equal(ticket.Payload, old.Payload) {
			stale++
			if before != calls {
				return errors.New("stale ticket started work")
			}
		}
		receipts++
		if receipts == budget {
			stop()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || receipts != budget || stale != 1 || calls != budget-1 {
		t.Fatal("peer consumption", err, receipts, stale, calls)
	}
	verify(0)
	row = lookup()
	dead, err := q.Dead(ctx, 5)
	if err != nil || row.Attempts != budget {
		t.Fatal(row, err)
	}
	if budget == 2 {
		if row.State != "done" || len(dead) != 0 {
			t.Fatal(row, dead)
		}
		t.Log("peer recovered: attempts=2 effects=1 pending=0")
	} else {
		if row.State != "dead" || row.Reason != "lease_expired" || !slices.Equal(dead, []string{id}) {
			t.Fatal(row, dead)
		}
		t.Log("final attempt expired: dead=1 effects=1 pending=0")
	}
}
