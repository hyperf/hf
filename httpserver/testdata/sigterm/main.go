// A real process for verify.py. stdin gates handler completion, stdout records
// lifecycle events. No test control route or signal handling in the library.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/httpserver"
)

var started = time.Now()

func event(name string, data ...any) {
	fmt.Println(time.Since(started).Microseconds(), name, fmt.Sprint(data...))
}

type listener struct{ net.Listener }

func (l listener) Close() error {
	err := l.Listener.Close()
	event("listener_closed")
	return err
}

func run(mode string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	grace := 250 * time.Millisecond
	if mode == "graceful" {
		grace = 3 * time.Second
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer event("handler_return")
		event("entered")
		if mode != "graceful" {
			<-r.Context().Done()
			event("canceled", r.Context().Err())
			if mode == "stuck" {
				select {}
			}
		}
		if _, err := io.ReadFull(os.Stdin, make([]byte, 1)); err != nil {
			panic(err)
		}
		if mode == "graceful" {
			if r.Context().Err() != nil {
				panic("early cancellation")
			}
			if _, err := io.WriteString(w, "complete"); err != nil {
				panic(err)
			}
		}
	})
	c, err := di.Build(func(reg *di.Registry) error {
		return di.Provide(reg, func(c *di.Container) (http.Handler, error) {
			for _, name := range []string{"A", "B"} {
				event("own", name)
				if err := c.Own(func() error { event("release", name); return nil }); err != nil {
					return nil, err
				}
			}
			return h, nil
		})
	})
	if err != nil {
		return err
	}
	handler, err := di.Get[http.Handler](c)
	if err != nil {
		return errors.Join(err, c.Close())
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return errors.Join(err, c.Close())
	}
	event("ready", ln.Addr(), " ", grace.Milliseconds())
	return httpserver.Serve(ctx, listener{ln}, handler, c.Close, grace)
}

func main() {
	if err := run(os.Args[1]); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			event("timeout", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	event("stopped")
}
