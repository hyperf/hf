package redisjob

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/hyperf/hf/queue"
)

func TestRetryHint(t *testing.T) {
	cause := errors.New("temporary")
	if RetryAfter(nil, time.Second) != nil || RetryAfter(cause, -1) != cause || RetryAfter(cause, 0) != cause {
		t.Fatal("invalid delay handling")
	}
	hint := RetryAfter(cause, time.Millisecond+1)
	if !errors.Is(hint, cause) || hint.Error() != cause.Error() {
		t.Fatal(hint)
	}
	for _, tc := range []struct {
		err    error
		reason string
		wait   int64
	}{
		{fmt.Errorf("wrapped: %w", hint), "retry", 2},
		{RetryAfter(queue.Permanent(cause), time.Hour), "permanent", 0},
		{RetryAfter(cause, math.MaxInt64), "retry", 9223372036855},
	} {
		reason, wait := one(t.Context(), func(context.Context, queue.Message) error { return tc.err }, queue.Message{})
		if reason != tc.reason || wait != tc.wait {
			t.Fatal(reason, wait)
		}
	}
	q := makeQ(t, options())
	for _, delay := range []time.Duration{-1, time.Nanosecond} {
		if err := q.ReplayAfter(t.Context(), "a", 0, delay); !errors.Is(err, queue.ErrInvalid) {
			t.Fatal(err)
		}
	}
}

func TestLiveDeferredReplay(t *testing.T) {
	cfg := liveOptions(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg.Attempts = 3
	cfg.RetryDelays = []time.Duration{time.Millisecond, 500 * time.Millisecond}
	var ticket queue.Message
	cfg.Driver = transport{send: func(_ context.Context, m queue.Message) error {
		ticket = m
		return nil
	}}
	calls := 0
	cfg.Handler = func(_ context.Context, m queue.Message) error {
		calls++
		if m.Generation == 1 {
			return nil
		}
		wait := time.Millisecond
		if calls == 1 {
			wait = 500 * time.Millisecond
		}
		return RetryAfter(errors.New("private"), wait)
	}
	q := makeQ(t, cfg)
	m, _ := queue.NewMessage("id", "mail", 1)
	check(q.Publish(ctx, m))
	pump := func(want int) {
		t.Helper()
		n, err := q.Pump(ctx, 1)
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	clock := func() time.Time {
		t.Helper()
		now, err := cfg.Redis.Time(ctx).Result()
		check(err)
		return now.Truncate(time.Millisecond)
	}
	checkDelay := func(start time.Time, count int) {
		t.Helper()
		q = makeQ(t, cfg)
		r, err := q.Lookup(ctx, m.ID)
		check(err)
		if r.State != "scheduled" || r.Attempts != count || r.NextAt.Before(start.Add(500*time.Millisecond)) {
			t.Fatal("incorrect schedule", r, start)
		}
		if count > 0 && r.Reason != "retry" {
			t.Fatal("unexpected reason", r.Reason)
		}
		if remaining := r.NextAt.Sub(clock()); remaining > 100*time.Millisecond {
			pump(0)
		}
		time.Sleep(r.NextAt.Sub(clock()) + 25*time.Millisecond)
	}
	for i := 1; i <= 3; i++ {
		pump(1)
		before := clock()
		check(q.Handle(ctx, ticket))
		check(q.Handle(ctx, ticket))
		if i < 3 {
			checkDelay(before, i)
		}
	}
	dead, err := q.Dead(ctx, 10)
	check(err)
	if len(dead) != 1 || dead[0] != m.ID || calls != 3 {
		t.Fatal(dead, calls)
	}
	before := clock()
	check(q.ReplayAfter(ctx, m.ID, 0, 500*time.Millisecond))
	if err := q.ReplayAfter(ctx, m.ID, 0, 0); !errors.Is(err, ErrConflict) {
		t.Fatal("stale replay", err)
	}
	check(q.Handle(ctx, ticket))
	checkDelay(before, 0)
	pump(1)
	check(q.Handle(ctx, ticket))
	r, err := q.Lookup(ctx, m.ID)
	check(err)
	dead, err = q.Dead(ctx, 10)
	check(err)
	if len(dead) != 0 || calls != 4 || r.State != "done" || r.Attempts != 1 || r.Message.Generation != 1 {
		t.Fatal(dead, calls, r)
	}
	t.Log("retry floor and stored schedule preserved, generation 0 dead after 3 attempts, delayed generation 1 completed once")
}
