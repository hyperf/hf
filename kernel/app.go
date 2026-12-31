// Package kernel owns one immutable assembly for the HTTP and CLI entry points.
package kernel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/event"
	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/invocation"
	"github.com/hyperf/hf/web"
)

type Command func(context.Context, []string) (string, error)
type App struct {
	Container *di.Container
	Config    *config.Repository
	Bus       *event.NamedDispatcher
	HTTP      http.Handler
	Commands  map[string]Command
	Routes    []web.Route
	Lifecycle *Lifecycle

	runtime    config.Runtime
	timeouts   httpserver.HTTPTimeouts
	drainDelay time.Duration
	shutdown   shutdown
	draining   atomic.Bool
}

const Boot = "framework.BootApplication"

// Publish derives the same package-qualified key as the compiler. Only pointers
// to named concrete events belong to the generated subscription table.
func Publish(ctx context.Context, bus *event.NamedDispatcher, payload any) error {
	v := reflect.ValueOf(payload)
	if !v.IsValid() || v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return errors.New("event must be a non-nil pointer to a named struct")
	}
	t := v.Elem().Type()
	if t.PkgPath() == "" || t.Name() == "" {
		return errors.New("anonymous event")
	}
	return bus.Dispatch(ctx, t.PkgPath()+"."+t.Name(), payload)
}

// Build assembles an app with an independent lifecycle.
func Build(cfg *config.Repository, bus *event.NamedDispatcher, services []di.Provider, bind func(*App) error) (out *App, err error) {
	return BuildContext(context.Background(), cfg, bus, services, bind)
}

// BuildContext validates configuration before acquiring dependencies, binds
// routes and listeners, dispatches Boot, then starts registered components.
// Constructors and bind may register listeners but cannot dispatch on bus.
// Publish from Boot or a Start hook once the listeners are ready.
// The startup context does not control the lifetime of a successful App.
func BuildContext(ctx context.Context, cfg *config.Repository, bus *event.NamedDispatcher, services []di.Provider, bind func(*App) error) (out *App, err error) {
	if ctx == nil || cfg == nil || bus == nil || bind == nil {
		return nil, errors.New("kernel: missing assembly inputs")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Snapshot overrides once. Boot listeners can still supply application
	// defaults but cannot override a deployment's explicit environment.
	env := map[string]string{}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	runtime, err := config.LoadRuntime(cfg, func(k string) (string, bool) {
		v, ok := os.LookupEnv(k)
		if ok {
			env[k] = v
		}
		return v, ok
	})
	if err != nil {
		return nil, err
	}
	apply := func(r config.Runtime) {
		cfg.Set("http.addr", r.HTTPAddr)
		cfg.Set("http.max_json_bytes", r.MaxJSONBytes)
		cfg.Set("shutdown.grace", r.ShutdownGrace)
	}
	apply(runtime)
	finishBinding, err := bus.BeginBinding()
	if err != nil {
		return nil, err
	}
	defer finishBinding() // Also release the caller's bus on startup failure.
	lc := &Lifecycle{}
	defaults := []di.Provider{
		func(r *di.Registry) error {
			return di.Provide(r, func(*di.Container) (*config.Repository, error) { return cfg, nil })
		},
		func(r *di.Registry) error {
			return di.Provide(r, func(*di.Container) (*event.NamedDispatcher, error) { return bus, nil })
		},
		func(r *di.Registry) error {
			return di.Provide(r, func(*di.Container) (*Lifecycle, error) { return lc, nil })
		},
	}
	c, err := di.Build(append(defaults, services...)...)
	if err != nil {
		lc.seal()
		return nil, err
	}
	a := &App{Container: c, Config: cfg, Bus: bus, Commands: map[string]Command{}, Lifecycle: lc, runtime: runtime}
	// Build owns this fresh instance until the last hook has returned.
	ctx, startup, err := a.shutdown.enter(ctx, startupSession)
	if err != nil {
		return nil, errors.Join(err, a.Close())
	}
	defer func() {
		crash := recover()
		canceled := ctx.Err()
		// On failure never reopen the gate between startup and rollback.
		if out == nil || err != nil || canceled != nil {
			a.RequestShutdown()
			a.shutdown.leave(startup)
		} else if a.shutdown.leave(startup) {
			canceled = context.Canceled
		}
		if canceled != nil && !errors.Is(err, canceled) {
			err = errors.Join(err, canceled)
		}
		if err != nil || out == nil {
			out = nil
			err = errors.Join(err, a.Close())
		}
		if crash != nil {
			panic(crash)
		}
	}()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = bind(a); err != nil {
		return nil, err
	}
	finishBinding()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = bus.Dispatch(ctx, Boot, a); err != nil {
		return nil, fmt.Errorf("boot: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	runtime, err = config.LoadRuntime(cfg, lookup)
	if err != nil {
		return nil, err
	}
	a.drainDelay, err = cfg.DrainDelay(runtime.ShutdownGrace)
	if err != nil {
		return nil, err
	}
	a.timeouts.Read, a.timeouts.Write, a.timeouts.Idle, err = cfg.HTTPTimeouts()
	if err != nil {
		return nil, err
	}
	a.runtime = runtime
	apply(runtime)
	opts := web.Options{Events: bus, Routes: a.Routes, MaxJSONBytes: int64(runtime.MaxJSONBytes)}
	// DI has already constructed all registered services. Existing applications
	// without the optional exception chain retain the standard text responses.
	if chain, lookupErr := di.Get[*web.ExceptionChain](c); lookupErr == nil {
		opts.Exceptions = *chain
	}
	if middleware, lookupErr := di.Get[*web.GlobalMiddleware](c); lookupErr == nil {
		opts.Global = *middleware
	}
	if router, lookupErr := di.Get[*web.Router](c); lookupErr == nil {
		opts, err = router.Mount(opts)
		if err != nil {
			return nil, err
		}
		a.Routes = opts.Routes
	}
	handler, err := web.NewServer(opts)
	if err != nil {
		return nil, err
	}
	// The web adapter owns the HTTP scope through the Terminated event.
	a.HTTP = a.admission(handler)
	for name, command := range a.Commands {
		a.Commands[name] = func(ctx context.Context, args []string) (string, error) {
			if ctx == nil {
				return "", errors.New("kernel: missing command context")
			}
			ctx, call, err := a.shutdown.enter(ctx, commandSession)
			if err != nil {
				return "", err
			}
			defer a.shutdown.leave(call)
			return invocation.Run(ctx, invocation.Command, name, func(child context.Context) (string, error) {
				return command(child, args)
			})
		}
	}
	if err = lc.start(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

// Runtime returns an immutable snapshot of the settings used at startup.
func (a *App) Runtime() config.Runtime { return a.runtime }

// BeginDrain stops accepting new HTTP work on the assembled handler. It is
// idempotent and one-way. The existing liveness probe remains available.
// Cancel RunContext separately when traffic removal has propagated.
func (a *App) BeginDrain() { a.draining.Store(true) }

// Draining reports whether HTTP admission has stopped. It does not indicate
// that in-flight handlers or background work have finished.
func (a *App) Draining() bool { return a.draining.Load() }

func (a *App) admission(next http.Handler) http.Handler {
	// Allow only the explicitly registered liveness route. A wildcard
	// business endpoint must not bypass the gate by requesting /healthz.
	var get, head, dynamicHead bool
	for _, route := range a.Routes {
		if route.Pattern == "/healthz" {
			get = get || strings.EqualFold(route.Method, http.MethodGet)
			head = head || strings.EqualFold(route.Method, http.MethodHead)
		} else if strings.EqualFold(route.Method, http.MethodHead) && strings.HasPrefix(route.Pattern, "/{") && strings.Count(route.Pattern, "/") == 1 {
			dynamicHead = true
		}
	}
	// The router prefers an explicit HEAD match to a GET fallback.
	head = head || get && !dynamicHead
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed := !a.Draining() || r.URL.EscapedPath() == "/healthz" &&
			(get && r.Method == http.MethodGet || head && r.Method == http.MethodHead)
		if !allowed || !a.shutdown.admitHTTP() {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		defer a.shutdown.active.Done()
		next.ServeHTTP(w, r)
	})
}

// Call invokes a command by its full registered name and passes args verbatim.
func (a *App) Call(ctx context.Context, name string, args ...string) (string, error) {
	if !a.shutdown.ready() {
		return "", errors.New("kernel: application closed or starting")
	}
	f, ok := a.Commands[name]
	if !ok {
		return "", fmt.Errorf("unknown command %q", name)
	}
	return f(ctx, args)
}

// ResolveCommand selects the longest registered name matching whole arguments.
// A "--" immediately after the name separates it from its arguments. If no
// command matches, Call will report the first argument as the unknown name.
func ResolveCommand(commands map[string]Command, args []string) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}
	name, used := args[0], 1
	prefix := name + " "
	for candidate := range commands {
		if !strings.HasPrefix(candidate, prefix) {
			continue
		}
		// Split only registered names. A quoted argument stays a single value.
		words := strings.Split(candidate, " ")
		if len(words) > used && len(words) <= len(args) && !slices.Contains(words, "--") && slices.Equal(words, args[:len(words)]) {
			name, used = candidate, len(words)
		}
	}
	if used < len(args) && args[used] == "--" {
		used++
	}
	return name, args[used:]
}

// Run takes ownership of a freshly created App. The process is responsible
// for displaying the returned error and selecting its exit code.
func Run(a *App, args []string) (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return RunContext(ctx, a, args, os.Stdout)
}

// RunContext owns and closes a freshly built app. It does not install signal
// handlers. Cancel ctx to stop serving or notify a running command.
func RunContext(ctx context.Context, a *App, args []string, output io.Writer) (err error) {
	if a == nil {
		return errors.New("kernel: missing application")
	}
	invalid := ctx == nil || output == nil
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, owner, err := a.shutdown.enter(ctx, runSession)
	if err != nil {
		return err
	}
	defer func() {
		a.RequestShutdown()
		a.shutdown.leave(owner)
		err = errors.Join(err, a.Close())
	}()
	if invalid {
		return errors.New("kernel: missing context or output")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) > 0 && args[0] != "serve" {
		name, rest := ResolveCommand(a.Commands, args)
		result, err := a.Call(ctx, name, rest...)
		if err == nil {
			_, err = fmt.Fprintln(output, result)
		}
		return err
	}
	addr := a.runtime.HTTPAddr
	if len(args) > 2 {
		return errors.New("usage: serve [address]")
	}
	if len(args) > 1 {
		addr = args[1]
		if err := config.ValidateHTTPAddr(addr); err != nil {
			return err
		}
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			err = errors.Join(err, ln.Close())
		}
	}()
	if _, err = fmt.Fprintln(output, "LISTEN", ln.Addr()); err != nil {
		return err
	}
	handedOff = true
	if a.drainDelay > 0 {
		var finish func()
		ctx, finish = a.delayedShutdown(ctx)
		defer finish()
	}
	stopDrain := context.AfterFunc(ctx, a.BeginDrain)
	defer stopDrain()
	return httpserver.ServeWithTimeouts(ctx, ln, a.HTTP, nil, a.runtime.ShutdownGrace, a.timeouts)
}
