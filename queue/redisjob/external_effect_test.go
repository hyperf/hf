package redisjob

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisstream"
)

// Redis coordinates the job and the stream. The HTTP service has its own
// ledger and applies the first request before dropping its response.
func TestM49ExternalEffect(t *testing.T) {
	if os.Getenv("M49_EXTERNAL") != "1" {
		t.Skip("run .github/checks/core/support.sh live with a disposable Redis")
	}
	if os.Getenv("HF_M12_REDIS_ADDR") != "127.0.0.1:16379" || os.Getenv("M12_REDIS") != "1" {
		t.Fatal("expected the isolated Redis fixture")
	}
	for _, tc := range []struct {
		name    string
		dedup   bool
		effects int
	}{
		{"keyed", true, 1},
		{"unprotected", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cfg := liveOptions(t)
			cfg.Timeout, cfg.Lease = 2*time.Second, 4*time.Second
			cfg.Attempts, cfg.Backoff = 2, 0
			stream := cfg.Prefix + "|invoices"
			driver, err := redisstream.NewExclusive(redisstream.Config{Client: cfg.Redis, Stream: stream, Group: "invoices"})
			if err != nil {
				t.Fatal(err)
			}
			defer driver.Close()
			cfg.Driver = driver
			msg, err := queue.NewMessage("invoice-"+rand.Text(), "charge", 7)
			if err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			calls, effects := 0, 0
			seen := map[string]bool{}
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Header.Get("Idempotency-Key")
				body, err := io.ReadAll(io.LimitReader(r.Body, 16))
				if err != nil || r.Method != http.MethodPost || key != msg.ID || !bytes.Equal(body, msg.Payload) {
					t.Error("wrong business key or request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				calls++
				if !tc.dedup || !seen[key] {
					effects++
				}
				seen[key] = true
				if calls == 1 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer service.Close()
			// One fresh connection per attempt. Only the queue retries.
			client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
			defer client.CloseIdleConnections()
			cfg.Handler = func(ctx context.Context, m queue.Message) error {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, service.URL, bytes.NewReader(m.Payload))
				if err != nil {
					return err
				}
				req.Header.Set("Idempotency-Key", m.ID)
				res, err := client.Do(req)
				if err != nil {
					return err
				}
				defer res.Body.Close()
				if res.StatusCode != http.StatusNoContent {
					return queue.Permanent(errors.New("charge rejected"))
				}
				return nil
			}
			q := makeQ(t, cfg)
			if err := q.Publish(ctx, msg); err != nil {
				t.Fatal(err)
			}
			for attempt := 1; attempt <= 2; attempt++ {
				if n, err := q.Pump(ctx, 1); err != nil || n != 1 {
					t.Fatal("publish", n, err)
				}
				once, stop := context.WithCancel(ctx)
				err := driver.Consume(once, func(work context.Context, ticket queue.Message) error {
					defer stop()
					return q.Handle(work, ticket)
				})
				stop()
				if !errors.Is(err, context.Canceled) || ctx.Err() != nil {
					t.Fatal("consume", err)
				}
				record, err := q.Lookup(ctx, msg.ID)
				if err != nil || record.Attempts != attempt || record.Message.ID != msg.ID ||
					attempt == 1 && (record.State != "scheduled" || record.Reason != "retry") ||
					attempt == 2 && record.State != "done" {
					t.Fatal("job", record, err)
				}
				pending, err := cfg.Redis.XPending(ctx, stream, "invoices").Result()
				if err != nil || pending.Count != 0 {
					t.Fatal("pending", pending, err)
				}
				mu.Lock()
				gotCalls, gotEffects := calls, effects
				mu.Unlock()
				if gotCalls != attempt || gotEffects != min(attempt, tc.effects) {
					t.Fatalf("attempt=%d requests=%d effects=%d", attempt, gotCalls, gotEffects)
				}
				t.Logf("id=%s attempt=%d state=%s requests=%d effects=%d pending=0", msg.ID, attempt, record.State, gotCalls, gotEffects)
			}
			if n, err := q.Pump(ctx, 1); err != nil || n != 0 {
				t.Fatal("unexpected retry", n, err)
			}
		})
	}
}
