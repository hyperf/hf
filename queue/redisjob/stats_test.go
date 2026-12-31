package redisjob

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hyperf/hf/queue"
)

func TestM18CanceledAdmin(t *testing.T) {
	q := makeQ(t, options())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if stats, err := q.Stats(ctx); !errors.Is(err, context.Canceled) || stats != (Stats{}) {
		t.Fatal(stats, err)
	}
	if err := q.ReplayAt(ctx, "cancel", 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLiveGenerationAndStats(t *testing.T) {
	ctx := t.Context()
	cfg := liveOptions(t)
	var ticket queue.Message
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error { ticket = m; return nil }}
	cfg.Handler = func(context.Context, queue.Message) error { return queue.Permanent(errors.New("private")) }
	q := makeQ(t, cfg)
	check := func(want Stats) {
		t.Helper()
		if got, err := q.Stats(ctx); err != nil || got != want {
			t.Fatal(got, err, want)
		}
	}
	check(Stats{})
	m, _ := queue.NewMessage("id", "job", "body")
	if err := q.Publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	park := func() {
		t.Helper()
		check(Stats{Outstanding: 1, Due: 1})
		if n, err := q.Pump(ctx, 1); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		check(Stats{Outstanding: 1})
		if err := q.Handle(ctx, ticket); err != nil {
			t.Fatal(err)
		}
		check(Stats{Dead: 1})
	}
	park()
	const contenders = 16
	var scheduled atomic.Int32
	var requests sync.WaitGroup
	for range contenders {
		requests.Go(func() {
			err := q.ReplayAt(ctx, m.ID, 0)
			if err == nil {
				scheduled.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		})
	}
	requests.Wait()
	if scheduled.Load() != 1 {
		t.Fatal("expected one replay winner", scheduled.Load())
	}
	park()
	if err := q.ReplayAt(ctx, m.ID, 0); !errors.Is(err, ErrConflict) {
		t.Fatal("old generation allowed a second replay", err)
	}
	check(Stats{Dead: 1})
	rec, err := q.Lookup(ctx, m.ID)
	if err != nil || rec.Message.Generation != 1 || rec.Attempts != 1 {
		t.Fatal(err, rec.Message.Generation, rec.Attempts)
	}
	t.Log("16 contenders, one replay winner; stale replay rejected after second failure")
}
