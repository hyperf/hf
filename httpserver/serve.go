// Package httpserver manages HTTP serving and graceful shutdown.
// Its types are shared with [github.com/hyperf/hf/application].
package httpserver

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/hyperf/hf/application"
)

// Drainer closes upgraded connections during HTTP shutdown.
type Drainer = application.Drainer

// HTTPTimeouts sets read, write and keep-alive idle deadlines.
// Zero disables the corresponding limit.
type HTTPTimeouts = application.HTTPTimeouts

// Serve takes ownership of ln. Canceling ctx starts graceful shutdown.
// After grace it cancels active requests, waiting for handlers and any
// Drainer to return before calling closeApp. The header timeout is five seconds.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, closeApp func() error, grace time.Duration) error {
	return application.Serve(ctx, ln, handler, closeApp, grace)
}

// ServeWithTimeouts adds network deadlines to Serve. They cannot interrupt a busy handler.
func ServeWithTimeouts(ctx context.Context, ln net.Listener, handler http.Handler, closeApp func() error, grace time.Duration, timeouts HTTPTimeouts) error {
	return application.ServeWithTimeouts(ctx, ln, handler, closeApp, grace, timeouts)
}
