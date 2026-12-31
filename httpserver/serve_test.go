package httpserver_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/hyperf/hf/httpserver"
)

var (
	acceptErr = errors.New("accept failed")
	closeErr  = errors.New("listener cleanup failed")
	appErr    = errors.New("application cleanup failed")
)

type listener struct {
	net.Listener
	accepted chan struct{}
	closed   chan struct{}
	failNext chan struct{}
	closeErr error
}

func listen(t *testing.T) *listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return &listener{Listener: ln, accepted: make(chan struct{}, 8), closed: make(chan struct{})}
}

func (l *listener) Accept() (net.Conn, error) {
	if l.failNext != nil && len(l.accepted) > 0 {
		select {
		case <-l.failNext:
			return nil, acceptErr
		case <-l.closed:
			return nil, net.ErrClosed
		}
	}
	conn, err := l.Listener.Accept()
	if err == nil {
		l.accepted <- struct{}{}
	}
	return conn, err
}

func (l *listener) Close() error {
	err := l.Listener.Close()
	close(l.closed)
	return errors.Join(err, l.closeErr)
}

func wait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for lifecycle event")
		panic("unreachable")
	}
}

func request(t *testing.T, l *listener, suffix string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: local\r\nConnection: close\r\n"+suffix); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDrain(t *testing.T) {
	type key struct{}
	ctx, stop := context.WithCancel(context.WithValue(t.Context(), key{}, "value"))
	defer stop()
	l := listen(t)
	entered := make(chan struct{}, 3)
	finish := make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-finish
		if r.Context().Err() != nil || r.Context().Value(key{}) != "value" {
			t.Error("request canceled early or context value lost")
		}
		w.WriteHeader(204)
	})
	done := make(chan error, 1)
	calls := 0
	go func() {
		done <- httpserver.Serve(ctx, l, h, func() error { calls++; return nil }, 3*time.Second)
	}()
	clients := []net.Conn{request(t, l, "\r\n"), request(t, l, "\r\n")}
	wait(t, entered)
	wait(t, entered)
	// This connection is already accepted but has not sent a complete header.
	late := request(t, l, "")
	for range 3 {
		wait(t, l.accepted)
	}
	stop()
	wait(t, l.closed)
	_, _ = io.WriteString(late, "\r\n")
	release()
	for _, client := range clients {
		resp, err := http.ReadResponse(bufio.NewReader(client), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Fatal(resp.Status)
		}
	}
	if err := wait(t, done); err != nil || calls != 1 || len(entered) != 0 {
		t.Fatalf("Serve=%v closes=%d unexpected requests=%d", err, calls, len(entered))
	}
}

func TestTimeoutWaitsForDefersAndJoinsErrors(t *testing.T) {
	for _, mode := range []string{"stop", "acceptFailure"} {
		t.Run(mode, func(t *testing.T) {
			l := listen(t)
			l.closeErr = closeErr
			if mode == "acceptFailure" {
				l.failNext = make(chan struct{})
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			entered, cleaning, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(finish) })
			defer release()
			finished := false
			h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				defer func() {
					close(cleaning)
					<-finish
					finished = true
				}()
				close(entered)
				<-r.Context().Done()
			})
			done := make(chan error, 1)
			closeApp := func() error {
				if !finished {
					t.Error("released dependencies before handler deferred cleanup")
				}
				return appErr
			}
			go func() { done <- httpserver.Serve(ctx, l, h, closeApp, 40*time.Millisecond) }()
			request(t, l, "\r\n")
			wait(t, entered)
			if mode == "stop" {
				stop()
			} else {
				close(l.failNext)
			}
			wait(t, cleaning)
			release()
			err := wait(t, done)
			if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, closeErr) || !errors.Is(err, appErr) ||
				errors.Is(err, acceptErr) != (mode == "acceptFailure") {
				t.Fatalf("missing or unexpected cause: %v", err)
			}
		})
	}
}

func TestEarlyExit(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	stop()
	for _, valid := range []bool{true, false} {
		l := listen(t)
		calls := 0
		var h http.Handler
		if valid {
			h = http.NotFoundHandler()
		}
		err := httpserver.Serve(ctx, l, h, func() error { calls++; return nil }, time.Second)
		wait(t, l.closed)
		if calls != 1 || (err == nil) != valid {
			t.Fatalf("valid=%v calls=%d error=%v", valid, calls, err)
		}
	}
}

func TestHTTPTimeouts(t *testing.T) {
	for _, limits := range []httpserver.HTTPTimeouts{{Read: -1}, {Write: -1}, {Idle: -1}} {
		l := listen(t)
		released := 0
		err := httpserver.ServeWithTimeouts(t.Context(), l, http.NotFoundHandler(), func() error { released++; return nil }, time.Second, limits)
		wait(t, l.closed)
		if err == nil || released != 1 {
			t.Fatalf("timeouts=%v err=%v released=%d", limits, err, released)
		}
	}
}

func TestStreamWithoutWriteTimeout(t *testing.T) {
	l := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		time.Sleep(350 * time.Millisecond)
		io.WriteString(w, "last\n")
	})
	done := make(chan error, 1)
	go func() {
		limits := httpserver.HTTPTimeouts{Read: 200 * time.Millisecond, Write: 0}
		done <- httpserver.ServeWithTimeouts(ctx, l, h, nil, time.Second, limits)
	}()
	c := request(t, l, "\r\n")
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(body) != "first\nlast\n" {
		t.Fatalf("stream=%q err=%v", body, err)
	}
	cancel()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}
