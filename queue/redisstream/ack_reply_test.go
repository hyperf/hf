package redisstream

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/data"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/outbox"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/redis/go-redis/v9"
)

// Only the stream driver's connection is faulted. The initial renewal loads
// the ownership script, whose ACK branch returns the integer result of XACK.
type ackFault struct {
	redis.UniversalClient
	stream, id     string
	armed, dropped atomic.Bool
	acks           atomic.Int32
}

func (f *ackFault) EvalSha(ctx context.Context, hash string, keys []string, args ...any) *redis.Cmd {
	if hash == owned.Hash() && len(keys) == 1 && keys[0] == f.stream &&
		len(args) >= 4 && args[0] == "billing" && args[2] == f.id && args[3] == "ack" {
		f.acks.Add(1)
		f.armed.Store(true)
		defer f.armed.Store(false)
	}
	return f.UniversalClient.EvalSha(ctx, hash, keys, args...)
}

type ackConn struct {
	net.Conn
	fault *ackFault
}

func (c ackConn) Read(p []byte) (int, error) {
	if !c.fault.armed.CompareAndSwap(true, false) {
		return c.Conn.Read(p)
	}
	// Consume the complete success frame even if split across TCP reads.
	// Never deliver any of it to the Redis decoder.
	defer c.Close()
	var reply [4]byte
	if _, err := io.ReadFull(c.Conn, reply[:]); err != nil {
		return 0, err
	}
	if string(reply[:]) != ":1\r\n" {
		return 0, fmt.Errorf("expected XACK success, got %q", reply)
	}
	c.fault.dropped.Store(true)
	return 0, io.ErrUnexpectedEOF
}

func TestM41LostXACK(t *testing.T) {
	if os.Getenv("M41_XACK") != "1" || os.Getenv("M3_DB_PORT") != "14000" {
		t.Skip("run .github/checks/messaging/redis-xack.sh with disposable MySQL and Redis")
	}
	db, closeDB, err := data.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if _, err := db.ExecContext(t.Context(), outbox.InboxSchema); err != nil {
		t.Fatal(err)
	}
	table := "ledger_" + rand.Text()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE "+table+" (invoice VARBINARY(255), amount INT) ENGINE=InnoDB"); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(t.Context(), "DROP TABLE "+table)
	for _, mode := range []string{"shared", "exclusive"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			id := "invoice-" + rand.Text()
			stream := "m41:" + id
			defer db.ExecContext(t.Context(), "DELETE FROM hf_inbox WHERE subscriber='billing' AND message_id=?", id)
			opts := redis.Options{Addr: "127.0.0.1:16479", Protocol: 2, MaxRetries: -1, ContextTimeoutEnabled: true}
			peer := redis.NewClient(&opts)
			defer peer.Close()
			defer peer.Del(t.Context(), stream, stream+"|job|"+id, stream+"|due", stream+"|dead")
			fault := &ackFault{stream: stream}
			brokerOpts := opts
			brokerOpts.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return ackConn{conn, fault}, nil
			}
			fault.UniversalClient = redis.NewClient(&brokerOpts)
			defer fault.Close()

			var writes atomic.Int32
			inbox, err := (outbox.Store{DB: db}).Inbox("billing", func(ctx context.Context, tx *sql.Tx, m queue.Message) error {
				if m.ID != id || string(m.Payload) != "75" {
					return queue.ErrInvalid
				}
				writes.Add(1)
				// No unique business key in this table to hide a repeated write.
				_, err := tx.ExecContext(ctx, "INSERT INTO "+table+" VALUES (?,75)", m.ID)
				return err
			})
			check(err)
			makeDriver := New
			if mode == "exclusive" {
				makeDriver = NewExclusive
			}
			consumer := func(client redis.UniversalClient) (*Driver, *redisjob.Queue) {
				t.Helper()
				d, err := makeDriver(Config{Client: client, Stream: stream, Group: "billing"})
				check(err)
				q, err := redisjob.New(redisjob.Config{Redis: peer, Prefix: stream, Driver: d,
					Handler: inbox, Attempts: 2, Timeout: 3 * time.Second, Lease: 5 * time.Second, Retention: time.Minute})
				check(err)
				return d, q
			}
			first, q := consumer(fault)
			defer first.Close()
			m, err := queue.NewMessage(id, "credit", 75)
			check(err)
			check(q.Publish(ctx, m))
			if n, err := q.Pump(ctx, 1); n != 1 || err != nil {
				t.Fatal("first pump", n, err)
			}
			entries, err := peer.XRange(ctx, stream, "-", "+").Result()
			check(err)
			if len(entries) != 1 {
				t.Fatal("expected one ticket")
			}
			fault.id = entries[0].ID
			var ticket queue.Message
			deliveries := 0
			once := func(d *Driver, jobs *redisjob.Queue) error {
				run, stop := context.WithCancel(ctx)
				defer stop()
				return d.Consume(run, func(work context.Context, msg queue.Message) error {
					defer stop()
					deliveries++
					ticket = msg
					return jobs.Handle(work, msg)
				})
			}
			if err := once(first, q); !errors.Is(err, io.ErrUnexpectedEOF) || fault.acks.Load() != 1 || !fault.dropped.Load() {
				t.Fatal("expected one lost successful ACK", err, fault.acks.Load(), fault.dropped.Load())
			}
			second, recovery := consumer(peer)
			defer second.Close()
			verify := func(want int) int64 {
				t.Helper()
				record, err := recovery.Lookup(ctx, id)
				check(err)
				pending, err := peer.XPending(ctx, stream, "billing").Result()
				check(err)
				length, err := peer.XLen(ctx, stream).Result()
				check(err)
				retained := int64(want)
				if mode == "exclusive" {
					retained = 0
				}
				var rows, total, completed int
				check(db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(amount),0) FROM "+table+" WHERE invoice=?", id).Scan(&rows, &total))
				check(db.QueryRowContext(ctx, "SELECT completed FROM hf_inbox WHERE subscriber='billing' AND message_id=?", id).Scan(&completed))
				if deliveries != want || ticket.ID != id || record.State != "done" || record.Attempts != 1 ||
					pending.Count != 0 || length != retained || writes.Load() != 1 || rows != 1 || total != 75 || completed != 1 {
					t.Fatal(deliveries, record, pending, length, writes.Load(), rows, total, completed)
				}
				return length
			}
			verify(1)
			check(recovery.Publish(ctx, m))
			if n, err := recovery.Pump(ctx, 1); n != 0 || err != nil {
				t.Fatal("duplicate publication", n, err)
			}
			// Force replays past each deduplication boundary independently.
			check(second.Publish(ctx, ticket))
			if err := once(second, recovery); !errors.Is(err, context.Canceled) {
				t.Fatal("ticket replay", err)
			}
			check(inbox(ctx, m))
			length := verify(2)
			t.Logf("%s XACK=1 reply dropped, deliveries=2 attempts=1 writes=1 total=75 receipts=1 pending=0 retained=%d id=%s", mode, length, id)
		})
	}
}
