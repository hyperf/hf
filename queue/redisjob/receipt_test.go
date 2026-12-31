package redisjob_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/data"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/redis/go-redis/v9"
)

// A dedicated queue connection drops one actual reply before the Redis
// decoder sees it. Broker acknowledgements use a different connection.
type receiptConn struct {
	net.Conn
	armed *atomic.Bool
}

func (c receiptConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.armed.CompareAndSwap(true, false) {
		c.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestM23LostReceipts(t *testing.T) {
	if os.Getenv("M23_LIVE") != "1" {
		t.Skip("requires disposable Redis and MySQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, closeDB, err := data.Open()
	check(err)
	defer closeDB()
	table := fmt.Sprintf("hf_receipt_%d", time.Now().UnixNano())
	_, err = db.ExecContext(ctx, "CREATE TABLE "+table+" (invoice VARCHAR(80) PRIMARY KEY, amount INT NOT NULL) ENGINE=InnoDB")
	check(err)
	defer db.ExecContext(t.Context(), "DROP TABLE "+table)
	const invoice = "order-42"
	var calls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Invoice") != invoice {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// The unique invoice is the business key, independent of ticket,
		// retry count and stream ID. Each ledger entry is itself the effect.
		_, err := db.ExecContext(r.Context(), "INSERT INTO "+table+" (invoice,amount) VALUES (?,75) ON DUPLICATE KEY UPDATE invoice=invoice", invoice)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if calls.Add(1) == 1 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer service.Close()
	var drop atomic.Bool
	client := func(fault bool) *redis.Client {
		opt := &redis.Options{Addr: "127.0.0.1:17379", Password: os.Getenv("M23_PASSWORD"), Protocol: 2, MaxRetries: -1, ContextTimeoutEnabled: true}
		if fault {
			opt.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return receiptConn{conn, &drop}, nil
			}
		}
		c := redis.NewClient(opt)
		t.Cleanup(func() { c.Close() })
		return c
	}
	state, broker, peer := client(true), client(false), client(false)
	prefix := "receipt-" + rand.Text()
	const id = "capture-7"
	defer peer.Del(t.Context(), prefix, prefix+"|job|"+id, prefix+"|due", prefix+"|dead")
	var attempts, disconnected atomic.Int32
	handler := func(work context.Context, m queue.Message) error {
		attempts.Add(1)
		if m.ID != id || string(m.Payload) != `"order-42"` {
			return queue.ErrInvalid
		}
		req, err := http.NewRequestWithContext(work, http.MethodPost, service.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-Invoice", invoice)
		resp, err := service.Client().Do(req)
		if err != nil {
			disconnected.Add(1)
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return errors.New("invoice rejected")
		}
		// The next command on the state client is the finish transition.
		drop.Store(true)
		return nil
	}
	consumer := func(store, stream *redis.Client) (*redisjob.Queue, *redisstream.Driver) {
		t.Helper()
		d, err := redisstream.NewExclusive(redisstream.Config{Client: stream, Stream: prefix, Group: "billing", Idle: 500 * time.Millisecond})
		check(err)
		t.Cleanup(func() { d.Close() })
		q, err := redisjob.New(redisjob.Config{
			Redis: store, Prefix: prefix, Driver: d, Handler: handler, Attempts: 3,
			Timeout: 3 * time.Second, Lease: 5 * time.Second, Retention: time.Minute,
		})
		check(err)
		return q, d
	}
	q, first := consumer(state, broker)
	recovery, second := consumer(peer, peer)
	pump := func() {
		t.Helper()
		if n, err := q.Pump(ctx, 1); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	once := func(q *redisjob.Queue, d *redisstream.Driver) error {
		run, stop := context.WithCancel(ctx)
		defer stop()
		return d.Consume(run, func(work context.Context, ticket queue.Message) error {
			err := q.Handle(work, ticket)
			stop()
			return err
		})
	}
	verify := func(want string, count int, pending int64) {
		t.Helper()
		row, err := recovery.Lookup(ctx, id)
		check(err)
		p, err := peer.XPending(ctx, prefix, "billing").Result()
		check(err)
		n, err := peer.XLen(ctx, prefix).Result()
		check(err)
		var rows, total int
		check(db.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(amount),0) FROM "+table).Scan(&rows, &total))
		if row.State != want || row.Attempts != count || p.Count != pending || n != pending ||
			rows != 1 || total != 75 || calls.Load() != int32(count) || attempts.Load() != int32(count) || disconnected.Load() != 1 {
			t.Fatal(row, p, n, rows, total, calls.Load(), attempts.Load(), disconnected.Load())
		}
	}
	m, err := queue.NewMessage(id, "capture", invoice)
	check(err)
	check(q.Publish(ctx, m))
	pump()
	if err := once(q, first); !errors.Is(err, context.Canceled) {
		t.Fatal("first attempt", err)
	}
	verify("scheduled", 1, 0)
	pump()
	if err := once(q, first); err == nil || errors.Is(err, context.Canceled) || drop.Load() {
		t.Fatal("expected lost Redis reply", err)
	}
	verify("done", 2, 1)
	if err := once(recovery, second); !errors.Is(err, context.Canceled) {
		t.Fatal("reclaim", err)
	}
	verify("done", 2, 0)
	check(q.Publish(ctx, m))
	if n, err := q.Pump(ctx, 1); n != 0 || err != nil {
		t.Fatal("reconnected producer published duplicate", n, err)
	}
	verify("done", 2, 0)
	t.Log("M23 receipts: HTTP reply lost, Redis finish reply lost, peer reclaimed, attempts=2 ledger=1 total=75 pending=0")
}
