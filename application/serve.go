// Package application owns the HTTP server and the lifetime of its dependencies.
// New callers can use [github.com/hyperf/hf/httpserver] with the same types.
package application

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// Drainer closes upgraded connections that net/http can no longer see.
// Drain runs once after admission stops, in parallel with HTTP shutdown.
// It must honor its deadline. Serve waits for it before releasing resources.
type Drainer interface {
	Drain(context.Context) error
}

// Serve takes ownership of ln and calls closeApp (if present) after the last
// synchronous handler returns. Canceling ctx starts a graceful shutdown. After
// grace, Serve closes connections and cancels all request contexts. A handler
// that still refuses to return must be dealt with by the process supervisor.
// Serve keeps the five-second header timeout and no other I/O deadlines.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, closeApp func() error, grace time.Duration) (err error) {
	return ServeWithTimeouts(ctx, ln, handler, closeApp, grace, HTTPTimeouts{})
}

// HTTPTimeouts sets network deadlines. Read includes the request headers,
// Write starts after reading the headers, and Idle limits keep-alive waits.
// Zero disables that deadline. These limits cannot interrupt a busy handler.
type HTTPTimeouts struct {
	Read, Write, Idle time.Duration
}

// ServeWithTimeouts has the ownership and shutdown behavior of Serve with
// additional read, write and idle limits. The header timeout remains five seconds.
func ServeWithTimeouts(ctx context.Context, ln net.Listener, handler http.Handler, closeApp func() error, grace time.Duration, timeouts HTTPTimeouts) (err error) {
	if closeApp != nil {
		defer func() { err = errors.Join(err, closeApp()) }()
	}
	if ln == nil {
		return errors.New("application: missing listener")
	}
	// net/http may discard the listener's Close error on Accept failure
	// or shutdown timeout. Keep it even when those failures coincide.
	closeListener := sync.OnceValue(ln.Close)
	defer func() {
		if e := closeListener(); e != nil && !errors.Is(err, e) {
			err = errors.Join(err, e)
		}
	}()
	if ctx == nil || handler == nil || grace <= 0 {
		return errors.New("application: require context, handler and positive shutdown grace")
	}
	if timeouts.Read < 0 || timeouts.Write < 0 || timeouts.Idle < 0 {
		return errors.New("application: HTTP timeouts must be nonnegative")
	}
	if timeouts.Idle == 0 {
		// net/http interprets zero as a fallback to ReadTimeout.
		timeouts.Idle = -1
	}
	if ctx.Err() != nil {
		return nil
	}

	// Preserve context values without passing the stop signal to active requests.
	requests, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	var admission sync.Mutex
	var active sync.WaitGroup
	draining := false
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       timeouts.Read,
		WriteTimeout:      timeouts.Write,
		IdleTimeout:       timeouts.Idle,
		BaseContext:       func(net.Listener) context.Context { return requests },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			admission.Lock()
			if draining || ctx.Err() != nil {
				admission.Unlock()
				http.Error(w, "shutting down", http.StatusServiceUnavailable)
				return
			}
			active.Add(1)
			admission.Unlock()
			defer active.Done()
			handler.ServeHTTP(w, r)
		}),
	}
	var serveErr error
	exited := make(chan struct{})
	go func() {
		serveErr = srv.Serve(ownedListener{ln, closeListener})
		close(exited)
	}()
	select {
	case <-ctx.Done():
	case <-exited: // even a permanent Accept error may leave live requests
	}

	// No Add may race a Wait on a zero counter, including on a connection
	// accepted just before the listener closed.
	admission.Lock()
	draining = true
	admission.Unlock()
	limit, stop := context.WithTimeout(context.Background(), grace)
	defer stop()
	// Upgraded connections and HTTP share the same grace window. A slow
	// drainer must not hold the listening socket open or prevent forced
	// cancellation of ordinary requests at the deadline.
	var drained <-chan error
	if d, ok := handler.(Drainer); ok {
		drained = startDrain(limit, d)
	}
	shutdownErr := srv.Shutdown(limit)
	<-exited
	if serveErr == http.ErrServerClosed && ctx.Err() != nil {
		serveErr = nil
	}
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, srv.Close())
		cancel()
	}
	var drainErr error
	if drained != nil {
		select {
		case drainErr = <-drained:
		case <-limit.Done():
			// Shutdown can finish early if only hijacked connections remain.
			// Signal cancellation, but never release dependencies under a
			// drainer that is still using them.
			cancel()
			drainErr = <-drained
		}
	}
	cancel()
	// Server.Close closes sockets but does not join the handlers.
	active.Wait()
	return errors.Join(serveErr, drainErr, shutdownErr)
}

func startDrain(ctx context.Context, d Drainer) <-chan error {
	done := make(chan error, 1)
	go func() {
		// Always notify Serve, including on panic or runtime.Goexit. Do not
		// expose the panic payload and never skip HTTP teardown on failure.
		err := errors.New("application: drainer exited without returning")
		defer func() {
			if recover() != nil {
				err = errors.New("application: drainer panicked")
			}
			if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
				err = errors.Join(err, ctx.Err())
			}
			done <- err
		}()
		err = d.Drain(ctx)
	}()
	return done
}

type ownedListener struct {
	net.Listener
	closeOnce func() error
}

func (ln ownedListener) Close() error { return ln.closeOnce() }
