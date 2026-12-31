package redisjob

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hyperf/hf/contextx"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/invocation"
	"github.com/hyperf/hf/queue"
)

func TestM17InvocationReliable(t *testing.T) {
	parent, scope := invocation.Begin(t.Context(), invocation.Command, "worker")
	defer scope.Close()
	created, released := 0, 0
	service := di.NewScoped(func(ctx context.Context) (int, func() error, error) {
		created++
		return created, func() error { released++; return queue.ErrPermanent }, nil
	})
	fn := func(ctx context.Context, m queue.Message) error {
		if info, ok := invocation.Current(ctx); !ok || info.Kind != invocation.Job || info.Name != m.Name || contextx.Has(ctx, "active") {
			t.Fatal("missing or reused attempt", info)
		}
		if err := contextx.Set(ctx, "active", true); err != nil {
			t.Fatal(err)
		}
		n, err := service.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch n {
		case 1:
			panic("job")
		case 2:
			return context.DeadlineExceeded
		default:
			return nil
		}
	}
	for i, want := range []string{"panic", "timeout", "done"} {
		got, _ := one(parent, fn, queue.Message{Name: "notification"})
		if got != want || released != i+1 || parent.Err() != nil || contextx.Has(parent, "active") {
			t.Fatal(got, released, parent.Err())
		}
	}
	t.Log("Redis job queue isolated panic, timeout and committed attempts")
}

func TestReliableOwnsWorkerAttempt(t *testing.T) {
	temporary := errors.New("temporary")
	for _, tc := range []struct {
		name              string
		business, release error
		reason            string
		wait              int64
	}{
		{"success", nil, queue.ErrPermanent, "done", 0},
		{"retry", RetryAfter(temporary, 17*time.Millisecond), queue.ErrPermanent, "retry", 17},
		{"cleanup timeout", temporary, context.DeadlineExceeded, "retry", 0},
		{"cleanup delay", temporary, RetryAfter(temporary, time.Hour), "retry", 0},
		{"timeout", context.DeadlineExceeded, queue.ErrPermanent, "timeout", 0},
		{"permanent", queue.Permanent(temporary), context.DeadlineExceeded, "permanent", 0},
		{"panic", nil, queue.ErrPermanent, "panic", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := queue.NewMessage("one", "audit", 1)
			if err != nil {
				t.Fatal(err)
			}
			calls, closed, parked := 0, 0, 0
			svc := di.NewScoped(func(context.Context) (int, func() error, error) {
				return 1, func() error { closed++; return tc.release }, nil
			})
			var registry queue.Registry
			if err := registry.Handle(msg.Name, func(ctx context.Context, m queue.Message) error {
				if _, err := svc.Get(ctx); err != nil {
					return err
				}
				calls++
				m.Payload[0] = '2'
				if tc.name == "panic" {
					panic("job failed")
				}
				return tc.business
			}); err != nil {
				t.Fatal(err)
			}
			w, err := queue.NewWorker(&registry, queue.Policy{Attempts: 2, DeadLetter: func(context.Context, queue.Failure) error { parked++; return nil }})
			if err != nil {
				t.Fatal(err)
			}
			throughMiddleware := func(ctx context.Context, m queue.Message) error {
				child, cancel := context.WithCancel(ctx)
				defer cancel()
				return w.Handle(child, m)
			}
			reason, wait := one(t.Context(), throughMiddleware, msg)
			if reason != tc.reason || wait != tc.wait || calls != 1 || closed != 1 || parked != 0 || string(msg.Payload) != "1" {
				t.Fatalf("reason=%s wait=%d calls=%d releases=%d parked=%d payload=%s", reason, wait, calls, closed, parked, msg.Payload)
			}
		})
	}
}

func TestIndependentWorkerFailure(t *testing.T) {
	child, err := queue.NewMessage("child", "audit", 1)
	if err != nil {
		t.Fatal(err)
	}
	parent := child
	parent.ID = "parent"
	cleanup := RetryAfter(context.DeadlineExceeded, time.Hour)
	svc := di.NewScoped(func(context.Context) (int, func() error, error) {
		return 1, func() error { return cleanup }, nil
	})
	var registry queue.Registry
	if err := registry.Handle(child.Name, func(ctx context.Context, _ queue.Message) error {
		if _, err := svc.Get(ctx); err != nil {
			return err
		}
		return RetryAfter(errors.New("temporary"), 17*time.Millisecond)
	}); err != nil {
		t.Fatal(err)
	}
	w, err := queue.NewWorker(&registry, queue.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, delay := range []time.Duration{0, 31 * time.Millisecond} {
		reason, wait := one(t.Context(), func(ctx context.Context, _ queue.Message) error {
			err := w.Handle(ctx, child)
			if !errors.Is(err, cleanup) {
				t.Fatal("child lost diagnostics")
			}
			wrapped := RetryAfter(fmt.Errorf("child: %w", err), delay)
			if delay != 0 && errors.Unwrap(wrapped) == nil {
				t.Fatal("lost single cause")
			}
			return errors.Join(wrapped, errors.New("parent"))
		}, parent)
		if reason != "retry" || wait != max(17, delay.Milliseconds()) {
			t.Fatalf("reason=%s wait=%d", reason, wait)
		}
	}
}
