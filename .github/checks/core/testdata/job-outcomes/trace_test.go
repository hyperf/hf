package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"example.org/demo/modules/dispatch"
	"example.org/demo/wired"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/hyperf/hf/telemetry"
	"github.com/redis/go-redis/v9"
)

func TestTraceDelivery(t *testing.T) {
	for _, producer := range []string{"plain", "trace", "legacy"} {
		for _, consumer := range []string{"plain", "trace"} {
			t.Run(producer+"-"+consumer, func(t *testing.T) {
				checkTraceDelivery(t, producer, consumer)
			})
		}
	}
}

// Verify the actual index. An ACK and a done record cannot detect an empty title.
func checkTraceDelivery(t *testing.T, producer, consumer string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HF_ENV", "test")
	root, err := wired.Build()
	must(err)
	defer func() { must(root.Close()) }()
	reg, err := di.Get[*queue.Registry](root.Container)
	must(err)
	idx, err := di.Get[*dispatch.Index](root.Container)
	must(err)
	w, err := queue.NewWorker(reg, queue.Policy{})
	must(err)
	handler := w.Handle
	r := telemetry.NewRecorder()
	if consumer == "trace" {
		handler = r.JobHandler(handler)
	}
	id := "trace_" + rand.Text()
	stream := id + "|stream"
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:" + os.Getenv("M18_REDIS_PORT"), MaxRetries: -1})
	defer c.Close()
	defer func() { must(c.Del(t.Context(), stream, id+"|job|"+id, id+"|due", id+"|dead").Err()) }()
	d, err := redisstream.New(redisstream.Config{Client: c, Stream: stream, Group: "trace"})
	must(err)
	defer d.Close()
	q, err := redisjob.New(redisjob.Config{Redis: c, Prefix: id, Driver: d, Handler: func(ctx context.Context, msg queue.Message) error {
		return handler(ctx, msg)
	}, Attempts: 2, Timeout: 2 * time.Second, Lease: 5 * time.Second, Retention: time.Minute})
	must(err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := queue.NewMessage(id, "title.index.v1", json.RawMessage(`{"title":"tea","future":"ignored"}`))
	must(err)
	switch producer {
	case "trace":
		must(r.PublishJob(ctx, q, m))
	case "legacy":
		m.Payload = json.RawMessage(`{"context":{"request_id":"old"},"body":{"title":"tea"}}`)
		must(q.Publish(ctx, m))
	default:
		must(q.Publish(ctx, m))
	}
	original, err := q.Lookup(ctx, id)
	must(err)
	must(q.Publish(ctx, original.Message))
	changed, err := queue.NewMessage(id, m.Name, dispatch.Change{Title: "changed"})
	must(err)
	if err := q.Publish(ctx, changed); !errors.Is(err, redisjob.ErrConflict) {
		t.Fatalf("conflicting intent %v", err)
	}
	consume := func(generation uint64, wantSuccess bool) {
		t.Helper()
		n, err := q.Pump(ctx, 1)
		must(err)
		if n != 1 {
			t.Fatal(n)
		}
		run, stop := context.WithCancel(ctx)
		defer stop()
		err = d.Consume(run, func(call context.Context, ticket queue.Message) error {
			defer stop()
			p, e := c.XPending(call, stream, "trace").Result()
			if e != nil {
				return e
			}
			if p.Count != 1 {
				return errors.New("missing pending ticket")
			}
			return q.Handle(call, ticket)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		p, err := c.XPending(ctx, stream, "trace").Result()
		must(err)
		rec, err := q.Lookup(ctx, id)
		must(err)
		dead, err := q.Dead(ctx, 2)
		must(err)
		row, ok := idx.Lookup(id)
		t.Logf("generation=%d state=%s/%s attempts=%d pending=%d dead=%d exists=%v title=%q", rec.Message.Generation, rec.State, rec.Reason, rec.Attempts, p.Count, len(dead), ok, row.Title)
		if p.Count != 0 || rec.Attempts != 1 || rec.Message.Generation != generation {
			t.Fatal("wrong ack, attempt count or generation")
		}
		if wantSuccess {
			if rec.State != "done" || !ok || row.Title != "tea" || len(dead) != 0 {
				t.Fatal("missing or corrupt delivery")
			}
		} else if ok || rec.State != "dead" || rec.Reason != "permanent" || len(dead) != 1 || dead[0] != id {
			t.Fatal("unsafe mismatch")
		}
	}
	matched := (producer == "plain") == (consumer == "plain")
	consume(0, matched)
	if !matched {
		// Reuse the stored envelope after correcting the consumer. No republish.
		handler = w.Handle
		if producer != "plain" {
			handler = r.JobHandler(handler)
		}
		must(q.ReplayAt(ctx, id, 0))
		consume(1, true)
		if err := q.ReplayAt(ctx, id, 0); !errors.Is(err, redisjob.ErrConflict) {
			t.Fatalf("stale replay: %v", err)
		}
	}
}
