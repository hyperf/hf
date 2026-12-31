package httpserver_test

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/httpserver"
)

type upgradeDrain struct {
	http.Handler
	drain func(context.Context) error
}

func (h upgradeDrain) Drain(ctx context.Context) error { return h.drain(ctx) }

func TestM18DrainDeadline(t *testing.T) {
	l := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, canceled := make(chan struct{}), make(chan struct{})
	draining, finish := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	var finished, closed atomic.Bool
	errFlush := errors.New("upgrade cleanup failed")
	h := upgradeDrain{
		Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			close(canceled)
		}),
		drain: func(limit context.Context) error {
			close(draining)
			// Simulate a delayed callback whose return is independent of HTTP.
			<-finish
			if !errors.Is(limit.Err(), context.DeadlineExceeded) {
				t.Error("missing shared deadline")
			}
			finished.Store(true)
			return errFlush
		},
	}
	done := make(chan error, 1)
	go func() {
		done <- httpserver.Serve(ctx, l, h, func() error {
			if !finished.Load() {
				t.Error("released dependencies under an active drainer")
			}
			closed.Store(true)
			return appErr
		}, 100*time.Millisecond)
	}()
	request(t, l, "\r\n")
	wait(t, started)
	cancel()
	wait(t, draining)
	// Neither the listener close nor handler cancellation may depend on
	// completion of the upgrade drainer.
	wait(t, l.closed)
	wait(t, canceled)
	if closed.Load() {
		t.Fatal("early application close")
	}
	release()
	err := wait(t, done)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errFlush) || !errors.Is(err, appErr) || !closed.Load() {
		t.Fatal(err)
	}
	t.Log("listener closed and request canceled at deadline while upgrade drain was blocked; release waited for both")
}

func TestM18DrainFaults(t *testing.T) {
	for _, mode := range []string{"panic", "goexit", "error"} {
		t.Run(mode, func(t *testing.T) {
			l := listen(t)
			l.closeErr = closeErr
			l.failNext = make(chan struct{})
			started, finish, invoked := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(finish) })
			defer release()
			var ended atomic.Bool
			errDrain := errors.New("upgrade failed")
			h := upgradeDrain{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					close(started)
					<-finish
					if r.Context().Err() != nil {
						t.Error("ordinary handler interrupted before deadline")
					}
					w.WriteHeader(http.StatusNoContent)
					ended.Store(true)
				}),
				drain: func(context.Context) error {
					defer close(invoked)
					switch mode {
					case "panic":
						panic("private input")
					case "goexit":
						runtime.Goexit()
					}
					return errDrain
				},
			}
			done := make(chan error, 1)
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				done <- httpserver.Serve(ctx, l, h, func() error {
					if !ended.Load() {
						t.Error("released dependencies under active handler")
					}
					calls++
					return appErr
				}, 3*time.Second)
			}()
			request(t, l, "\r\n")
			wait(t, started)
			close(l.failNext)
			wait(t, invoked)
			release()
			err := wait(t, done)
			if calls != 1 || !errors.Is(err, acceptErr) || !errors.Is(err, closeErr) || !errors.Is(err, appErr) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("unexpected teardown: calls=%d error=%v", calls, err)
			}
			if strings.Contains(err.Error(), "private input") ||
				mode == "panic" && !strings.Contains(err.Error(), "drainer panicked") ||
				mode == "goexit" && !strings.Contains(err.Error(), "exited without returning") ||
				mode == "error" && !errors.Is(err, errDrain) {
				t.Fatal(err)
			}
		})
	}
	t.Log("accept, listener close, upgrade drain and dependency errors retained; panic payload redacted")
}

func TestM18DrainHijacked(t *testing.T) {
	l := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upgraded, ended, cleanup := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(cleanup)
	var released atomic.Bool
	h := upgradeDrain{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(ended)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			close(upgraded)
			select {
			case <-r.Context().Done():
			case <-cleanup:
			}
		}),
		drain: func(limit context.Context) error {
			// net/http no longer tracks this socket. Returning from Shutdown
			// does not mean we should cancel its handler before grace expires.
			<-ended
			if !errors.Is(limit.Err(), context.DeadlineExceeded) {
				t.Error("hijacked handler canceled before grace")
			}
			released.Store(true)
			return nil
		},
	}
	done := make(chan error, 1)
	go func() {
		done <- httpserver.Serve(ctx, l, h, func() error {
			if !released.Load() {
				t.Error("released dependencies before hijacked handler and drain returned")
			}
			return nil
		}, 100*time.Millisecond)
	}()
	request(t, l, "\r\n")
	wait(t, upgraded)
	cancel()
	if err := wait(t, done); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	t.Log("real hijacked socket retained until grace expired; both handler and drainer joined")
}
