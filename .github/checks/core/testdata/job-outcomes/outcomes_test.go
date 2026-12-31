package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"example.org/demo/modules/app"
	"example.org/demo/wired"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/redis/go-redis/v9"
)

func TestJobOutcomes(t *testing.T) {
	for _, path := range []string{"direct", "worker"} {
		for _, tc := range []struct {
			mode    string
			cleanup error
			steps   []string
		}{
			{"temporary", queue.ErrPermanent, []string{"scheduled/retry", "done/"}},
			{"cleanup-timeout", context.DeadlineExceeded, []string{"scheduled/retry", "done/"}},
			{"success", queue.ErrPermanent, []string{"done/"}},
			{"permanent", context.DeadlineExceeded, []string{"dead/permanent"}},
			{"timeout", queue.ErrPermanent, []string{"scheduled/timeout", "dead/timeout"}},
			{"panic", queue.ErrPermanent, []string{"scheduled/panic", "dead/panic"}},
			{"exhaust", queue.ErrPermanent, []string{"scheduled/retry", "dead/retry"}},
		} {
			t.Run(path+"/"+tc.mode, func(t *testing.T) {
				checkOutcome(t, path, tc.mode, tc.cleanup, tc.steps)
			})
		}
	}
}

func checkOutcome(t *testing.T, path, mode string, cleanup error, steps []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := "outcome_" + rand.Text()
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CFG__REDIS__ADDR", "127.0.0.1:"+os.Getenv("M18_REDIS_PORT"))
	t.Setenv("HF_CFG__REDIS__PREFIX", id)
	t.Setenv("HF_CFG__REDIS__MAX_RETRIES", "-1")
	application, err := wired.Build()
	must(err)
	defer func() {
		if err := application.Close(); err != nil {
			t.Error(err)
		}
	}()
	client, err := di.Get[*redis.Client](application.Container)
	must(err)
	driver, err := di.Get[*redisstream.Driver](application.Container)
	must(err)
	stream := id + ":registry|stream"
	defer func() {
		if err := client.Del(t.Context(), stream, id+"|job|"+id, id+"|due", id+"|dead", id+"|commits").Err(); err != nil {
			t.Error(err)
		}
	}()
	probe, err := di.Get[*app.JobProbe](application.Container)
	must(err)
	probe.Cleanup = cleanup
	var handler queue.Handler
	parked := 0
	if path == "worker" {
		registry, err := di.Get[*queue.Registry](application.Container)
		must(err)
		policy := queue.Policy{}
		if mode == "exhaust" {
			policy.Attempts = 3
			policy.DeadLetter = func(context.Context, queue.Failure) error { parked++; return nil }
		}
		worker, err := queue.NewWorker(registry, policy)
		must(err)
		handler = worker.Handle
	} else {
		scoped, err := di.Get[*di.Scoped[*app.JobAttempt]](application.Container)
		must(err)
		handler = func(ctx context.Context, m queue.Message) error {
			attempt, err := scoped.Get(ctx)
			if err != nil {
				return err
			}
			var in app.Outcome
			if err := json.Unmarshal(m.Payload, &in); err != nil {
				return err
			}
			return app.RecordOutcome(ctx, m.ID, in, attempt, client)
		}
	}
	timeout := 3 * time.Second
	if mode == "timeout" {
		timeout = 100 * time.Millisecond
	}
	q, err := redisjob.New(redisjob.Config{Redis: client, Prefix: id, Driver: driver, Handler: handler,
		Attempts: 2, Timeout: timeout, Lease: 5 * time.Second, Retention: time.Minute})
	must(err)
	message, err := queue.NewMessage(id, "outcome", app.Outcome{Mode: mode})
	must(err)
	must(q.Publish(ctx, message))
	var diagnostics bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&diagnostics)

	// Stop after a single real ticket. Consume joins its XACK before returning.
	var ticket queue.Message
	consume := func(number int) {
		t.Helper()
		run, stop := context.WithCancel(ctx)
		defer stop()
		err := driver.Consume(run, func(work context.Context, m queue.Message) error {
			defer stop()
			pending, err := client.XPending(work, stream, "registry").Result()
			if err != nil {
				return err
			}
			if pending.Count != 1 {
				return errors.New("expected one pending ticket")
			}
			ticket = m
			return q.Handle(work, m)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("consume: %v", err)
		}
		pending, err := client.XPending(ctx, stream, "registry").Result()
		must(err)
		total, err := client.XLen(ctx, stream).Result()
		must(err)
		if pending.Count != 0 || total != int64(number) {
			t.Fatalf("stream entries=%d pending=%d", total, pending.Count)
		}
	}
	for i := 0; i <= len(steps); i++ {
		if i == len(steps) {
			// Resend the terminal ticket through Redis to simulate a lost receipt.
			must(driver.Publish(ctx, ticket))
		} else {
			n, err := q.Pump(ctx, 1)
			must(err)
			if n != 1 {
				t.Fatalf("published %d tickets", n)
			}
		}
		consume(i + 1)
		n := min(i+1, len(steps))
		record, err := q.Lookup(ctx, id)
		must(err)
		got := record.State + "/" + record.Reason
		dead, err := q.Dead(ctx, 2)
		must(err)
		var wantDead []string
		if strings.HasPrefix(steps[n-1], "dead/") {
			wantDead = []string{id}
		}
		commits, err := client.Get(ctx, id+"|commits").Int()
		if !errors.Is(err, redis.Nil) {
			must(err)
		}
		wantCommits := 0
		if steps[n-1] == "done/" {
			wantCommits = 1
		}
		t.Logf("state=%s attempts=%d calls=%d closed=%d commits=%d ack=%d dead=%d inner_dead=%d", got, record.Attempts, probe.Calls, probe.Closed, commits, i+1, len(dead), parked)
		if got != steps[n-1] || record.Attempts != n || probe.Calls != n || probe.Closed != n || commits != wantCommits || !slices.Equal(dead, wantDead) || parked != 0 {
			t.Fatalf("want %s at attempt %d with %d commits", steps[n-1], n, wantCommits)
		}
	}
	if n := strings.Count(diagnostics.String(), "scope cleanup failed"); n != len(steps) {
		t.Fatalf("expected one cleanup diagnostic per attempt, got %d", n)
	}
}
