package kernel_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/src/config"
	"github.com/hyperf/hf/src/di"
	"github.com/hyperf/hf/src/event"
	"github.com/hyperf/hf/src/kernel"
	"github.com/hyperf/hf/src/web"
)

func runtimeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HF_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("HF_SHUTDOWN_GRACE", "2s")
	t.Setenv("HF_HTTP_MAX_JSON_BYTES", "2")
}

func TestRuntimePreflight(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("HF_SHUTDOWN_GRACE", "0s")
	started := false
	service := func(*di.Registry) error { started = true; return nil }
	app, err := kernel.Build(config.New(nil), new(event.NamedDispatcher), []di.Provider{service}, func(*kernel.App) error { return nil })
	if err == nil || started || app != nil {
		t.Fatal("invalid configuration reached DI")
	}
}

func TestRuntimeRollback(t *testing.T) {
	runtimeEnv(t)
	var order []string
	record := func(v string) { order = append(order, v) }
	failure, cleanup := errors.New("failed"), errors.New("cleanup")
	type worker struct{}
	provider := func(r *di.Registry) error {
		return di.Provide(r, func(c *di.Container) (*worker, error) {
			lc, err := di.Get[*kernel.Lifecycle](c)
			if err != nil {
				return nil, err
			}
			cfg, err := di.Get[*config.Repository](c)
			if err != nil || cfg.Get("http.max_json_bytes", nil) != 2 {
				return nil, errors.New("constructor missed environment override")
			}
			record("acquire")
			if err = c.Own(func() error { record("release"); return nil }); err != nil {
				return nil, err
			}
			return &worker{}, lc.Append(kernel.Hook{Name: "first",
				Start: func(context.Context) error { record("start1"); return nil },
				Stop:  func(context.Context) error { record("stop1"); panic("stop panic") },
			})
		})
	}
	app, err := kernel.Build(config.New(nil), new(event.NamedDispatcher), []di.Provider{provider}, func(a *kernel.App) error {
		return a.Bus.On(kernel.Boot, 0, func(context.Context, any) error {
			record("boot")
			if err := a.Lifecycle.Append(kernel.Hook{Name: "second",
				Start: func(context.Context) error {
					record("start2")
					if a.HTTP == nil {
						t.Fatal("started before routing was ready")
					}
					return failure
				},
				Stop: func(ctx context.Context) error {
					record("stop2")
					if _, ok := ctx.Deadline(); !ok {
						t.Fatal("missing shutdown deadline")
					}
					return cleanup
				},
			}); err != nil {
				return err
			}
			return a.Lifecycle.Append(kernel.Hook{Name: "unused", Stop: func(context.Context) error { record("unused"); return nil }})
		})
	})
	if app != nil || !errors.Is(err, failure) || !errors.Is(err, cleanup) || !strings.Contains(err.Error(), "stop panic") {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"acquire", "boot", "start1", "start2", "stop2", "stop1", "release"}) {
		t.Fatal(order)
	}
	t.Log("startup failure and stop errors retained", order)
}

func TestRuntimeStartupPanic(t *testing.T) {
	runtimeEnv(t)
	stopped := false
	crash := errors.New("startup panic")
	defer func() {
		if recover() != crash || !stopped {
			t.Fatal("lost panic or stop hook")
		}
	}()
	_, _ = kernel.Build(config.New(nil), new(event.NamedDispatcher), nil, func(a *kernel.App) error {
		return a.Lifecycle.Append(kernel.Hook{Name: "partial",
			Start: func(context.Context) error { panic(crash) },
			Stop:  func(context.Context) error { stopped = true; return nil },
		})
	})
}

func TestRuntimeCancellation(t *testing.T) {
	runtimeEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := false
	app, err := kernel.BuildContext(ctx, config.New(nil), new(event.NamedDispatcher), nil, func(a *kernel.App) error {
		return a.Lifecycle.Append(kernel.Hook{Name: "cancel",
			Start: func(context.Context) error { cancel(); return nil },
			Stop:  func(ctx context.Context) error { stopped = ctx.Err() == nil; return nil },
		})
	})
	if app != nil || !errors.Is(err, context.Canceled) || !stopped {
		t.Fatal("rollback did not receive a fresh context", err)
	}
}

func TestRuntimeStopOnce(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("HF_SHUTDOWN_GRACE", "10ms")
	var calls atomic.Int32
	hook := kernel.Hook{Name: "bounded", Stop: func(ctx context.Context) error { calls.Add(1); <-ctx.Done(); return ctx.Err() }}
	app, err := kernel.Build(config.New(nil), new(event.NamedDispatcher), nil, func(a *kernel.App) error {
		if err := a.Lifecycle.Append(hook); err != nil {
			return err
		}
		if a.Lifecycle.Append(hook) == nil || a.Lifecycle.Append(kernel.Hook{}) == nil {
			t.Fatal("accepted duplicate or invalid registration")
		}
		a.Commands["once"] = func(context.Context, []string) (string, error) { return "ok", nil }
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hook.Name = "late"
	if app.Lifecycle.Append(hook) == nil {
		t.Fatal("accepted late registration")
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if err := app.Close(); !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	if _, err := app.Call(t.Context(), "once"); err == nil {
		t.Fatal("command after shutdown")
	}
	t.Log("32 concurrent closes, 1 stop invocation, shared deadline error")
}

type output chan string

func (o output) Write(p []byte) (int, error) { o <- string(p); return len(p), nil }

func TestRuntimeHTTP(t *testing.T) {
	runtimeEnv(t)
	cfg := config.New(nil)
	cfg.Set("http.max_json_bytes", 1024)
	var stopped atomic.Bool
	app, err := kernel.Build(cfg, new(event.NamedDispatcher), nil, func(a *kernel.App) error {
		// Boot must not override the operator's original environment snapshot.
		cfg.Set("http.max_json_bytes", 512)
		t.Setenv("HF_HTTP_MAX_JSON_BYTES", "2048")
		a.Routes = append(a.Routes, web.Route{Method: "POST", Pattern: "/ping", Handle: func(*http.Request) (web.Response, error) {
			return web.Text(200, "ok"), nil
		}})
		return a.Lifecycle.Append(kernel.Hook{Name: "http", Stop: func(context.Context) error { stopped.Store(true); return nil }})
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Set("http.max_json_bytes", 2048)
	if app.Runtime().MaxJSONBytes != 2 || app.Runtime().ShutdownGrace != 2*time.Second {
		t.Fatal(app.Runtime())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ready := make(output, 1)
	done := make(chan error, 1)
	go func() { done <- kernel.RunContext(ctx, app, nil, ready) }()
	var host string
	select {
	case <-ctx.Done():
		t.Fatal("listener timeout")
	case err := <-done:
		t.Fatal(err)
	case line := <-ready:
		host = strings.TrimSpace(strings.TrimPrefix(line, "LISTEN "))
	}
	if !strings.HasPrefix(host, "127.0.0.1:") {
		t.Fatal(host)
	}
	c := http.Client{Timeout: 3 * time.Second}
	defer c.CloseIdleConnections()
	for _, tc := range []struct {
		body string
		want int
	}{{"{}", 200}, {"[1]", 413}} {
		res, err := c.Post("http://"+host+"/ping", "application/json", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatal(res.StatusCode, tc)
		}
	}
	cancel()
	select {
	case err = <-done:
		if err != nil || !stopped.Load() {
			t.Fatal("shutdown", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("drain timeout")
	}
	t.Log("loopback HTTP 2-byte limit: 200/413, startup snapshot retained, canceled and drained")
}

var writeErr = errors.New("output failure")

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, writeErr }

func TestRuntimeExplicitAddress(t *testing.T) {
	runtimeEnv(t)
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	t.Setenv("HF_HTTP_ADDR", occupied.Addr().String())
	for _, cmd := range [][]string{{"serve", "127.0.0.1:0"}, {"ping"}} {
		stopped := false
		app, err := kernel.Build(config.New(nil), new(event.NamedDispatcher), nil, func(a *kernel.App) error {
			a.Commands["ping"] = func(context.Context, []string) (string, error) { return "ok", nil }
			return a.Lifecycle.Append(kernel.Hook{Name: "close", Stop: func(context.Context) error { stopped = true; return nil }})
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = kernel.RunContext(t.Context(), app, cmd, failedWriter{}); !errors.Is(err, writeErr) || !stopped {
			t.Fatal(cmd, err)
		}
	}
}

func TestRunCommandPaths(t *testing.T) {
	runtimeEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"schedule"}, "schedule"},
		{[]string{"schedule", "list", "foo bar"}, "schedule list|foo bar"},
		{[]string{"schedule", "list", "all", "details"}, "schedule list all|details"},
		{[]string{"schedule", "list all"}, "schedule|list all"},
		{[]string{"schedule list", "all"}, "schedule list|all"},
		{[]string{"schedule", "--", "list"}, "schedule|list"},
		{[]string{"schedule", "list", "--", "all"}, "schedule list|all"},
		{[]string{"schedule", "list", "--", "--", "all"}, "schedule list|--|all"},
		{[]string{"schedule", "x", "--", "list"}, "schedule|x|--|list"},
		{[]string{"jobs", "status", "--", "--help"}, "jobs status|--help"},
	} {
		app, err := kernel.Build(config.New(nil), new(event.NamedDispatcher), nil, func(a *kernel.App) error {
			for _, name := range []string{"schedule", "schedule list", "schedule list all", "jobs status"} {
				a.Commands[name] = func(_ context.Context, args []string) (string, error) {
					return strings.Join(append([]string{name}, args...), "|"), nil
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := app.Call(t.Context(), "schedule list", "--", "all"); err != nil || got != "schedule list|--|all" {
			t.Fatalf("Call changed arguments: %q %v", got, err)
		}
		var out strings.Builder
		if err := kernel.RunContext(t.Context(), app, tc.args, &out); err != nil || out.String() != tc.want+"\n" {
			t.Errorf("RunContext(%q) = %q, %v, want %q", tc.args, out.String(), err, tc.want)
		}
	}
}
