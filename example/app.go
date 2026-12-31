// Package example wires an application without PHP, third-party libraries,
// global registries or runtime discovery. The event recorder is a test observer.
package example

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/contextx"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/event"
	configprovider "github.com/hyperf/hf/provider"
	"github.com/hyperf/hf/web"
)

var origin = time.Now()

type Trace struct {
	Begin int64    `json:"begin"`
	End   int64    `json:"end"`
	ID    string   `json:"id"`
	Steps []string `json:"steps"`
}
type Observer func(Trace) error

func add(ctx context.Context, s string) {
	t := contextx.Get(ctx, "trace", nil).(*Trace)
	t.Steps = append(t.Steps, s)
}

type Greeting interface {
	Render(context.Context, string) string
}
type greeter struct{ cfg *config.Repository }

func (g *greeter) Render(ctx context.Context, name string) string {
	return fmt.Sprintf("%s %s/%s", g.cfg.Get("greeting.prefix", "default"), name, contextx.Get(ctx, "id", ""))
}

type message struct {
	text    string
	stopped bool
}

func (m *message) IsPropagationStopped() bool { return m.stopped }

var rejected = errors.New("rejected")

func listen(d *event.Dispatcher, observe Observer) error {
	lifecycle := func(phase string) event.Listener {
		return func(ctx context.Context, p any) error {
			e := p.(*web.RequestEvent)
			if phase == web.Received {
				id := e.Request.Header.Get("X-Id")
				if err := contextx.Set(ctx, "trace", &Trace{ID: id}); err != nil {
					return err
				}
				if contextx.Has(ctx, "id") {
					add(ctx, "leak")
				} else {
					add(ctx, "received")
				}
				return contextx.Set(ctx, "id", id)
			}
			label := "handled"
			if phase == web.Terminated {
				label = "terminated"
			}
			state := "ok"
			if e.Err != nil {
				state = "error"
			}
			add(ctx, fmt.Sprintf("%s/%d/%s", label, e.Response.Status, state))
			if phase == web.Terminated && observe != nil {
				t := contextx.Get(ctx, "trace", nil).(*Trace)
				t.ID = contextx.Get(ctx, "id", "").(string)
				return observe(*t)
			}
			return nil
		}
	}
	for _, name := range []string{web.Received, web.Handled, web.Terminated} {
		if err := d.On(name, 0, lifecycle(name)); err != nil {
			return err
		}
	}
	if err := d.On("message", 1, func(ctx context.Context, p any) error {
		add(ctx, "audit")
		p.(*message).text += "|audited"
		return nil
	}); err != nil {
		return err
	}
	return d.On("message", 20, func(ctx context.Context, p any) error {
		add(ctx, "check")
		mode := contextx.Get(ctx, "mode", "")
		if mode == "fail" {
			return rejected
		}
		m := p.(*message)
		m.stopped = mode == "stop"
		m.text += "|checked"
		return nil
	})
}

func outer(next web.Handler) web.Handler {
	return func(r *http.Request) (web.Response, error) {
		add(r.Context(), "outer.in")
		res, err := next(r)
		if err != nil {
			return res, err
		}
		add(r.Context(), "outer.out")
		res.Headers.Set("X-Outer", "1")
		return res, nil
	}
}
func gate(next web.Handler) web.Handler {
	return func(r *http.Request) (web.Response, error) {
		ctx := r.Context()
		add(ctx, "gate.in")
		mode := r.Header.Get("X-Mode")
		if mode == "deny" {
			add(ctx, "deny")
			return web.Text(403, "forbidden"), nil
		}
		if err := contextx.Set(ctx, "mode", mode); err != nil {
			return web.Response{}, err
		}
		res, err := next(r)
		if err == nil {
			add(ctx, "gate.out")
		}
		return res, err
	}
}
func conflict(r *http.Request, err error) (web.Response, bool) {
	if !errors.Is(err, rejected) {
		return web.Response{}, false
	}
	add(r.Context(), "conflict")
	return web.Text(409, err.Error()), true
}

type controller struct {
	c       *di.Container
	service Greeting
	d       *event.Dispatcher
}

func (a *controller) show(r *http.Request) (web.Response, error) {
	ctx := r.Context()
	add(ctx, "controller")
	shared, err := di.Get[Greeting](a.c)
	if err != nil {
		return web.Response{}, err
	}
	if shared == a.service {
		add(ctx, "shared")
	} else {
		add(ctx, "different")
	}
	fresh, err := di.Make[Greeting](a.c)
	if err != nil {
		return web.Response{}, err
	}
	if fresh != a.service {
		add(ctx, "fresh")
	} else {
		add(ctx, "reused")
	}
	if contextx.Get(ctx, "mode", "") == "yield" {
		t := contextx.Get(ctx, "trace", nil).(*Trace)
		t.Begin = time.Since(origin).Nanoseconds()
		select {
		case <-time.After(15 * time.Millisecond):
			t.End = time.Since(origin).Nanoseconds()
		case <-ctx.Done():
			return web.Response{}, ctx.Err()
		}
	}
	m := &message{text: a.service.Render(ctx, r.PathValue("name"))}
	if err := a.d.Dispatch(ctx, "message", m); err != nil {
		return web.Response{}, err
	}
	res := web.Text(200, m.text)
	res.Headers.Set("X-Id", contextx.Get(ctx, "id", "").(string))
	return res, nil
}

func services(observe Observer) di.Provider {
	return func(r *di.Registry) error {
		if err := di.Provide(r, func(*di.Container) (*config.Repository, error) {
			settings, err := configprovider.Merge(map[string]any{"greeting": map[string]any{"prefix": "Hi"}})
			if err != nil {
				return nil, err
			}
			return config.New(settings), nil
		}); err != nil {
			return err
		}
		if err := di.Provide(r, func(*di.Container) (*event.Dispatcher, error) {
			d := event.New()
			return d, listen(d, observe)
		}); err != nil {
			return err
		}
		return di.Provide(r, func(c *di.Container) (Greeting, error) {
			cfg, err := di.Get[*config.Repository](c)
			if err != nil {
				return nil, err
			}
			return &greeter{cfg}, nil
		})
	}
}
func routes(r *di.Registry) error {
	return di.Provide(r, func(c *di.Container) (*web.App, error) {
		service, err := di.Get[Greeting](c)
		if err != nil {
			return nil, err
		}
		d, err := di.Get[*event.Dispatcher](c)
		if err != nil {
			return nil, err
		}
		a := &controller{c, service, d}
		return web.New(d, []web.Route{{Method: "GET", Pattern: "/hello/{name}", Handle: a.show, Middleware: []web.Middleware{gate}}}, []web.Middleware{outer}, conflict)
	})
}
func New(observe Observer) (http.Handler, func() error, error) {
	c, err := di.Build(routes, services(observe))
	if err != nil {
		return nil, nil, err
	}
	app, err := di.Get[*web.App](c)
	if err != nil {
		return nil, nil, errors.Join(err, c.Close())
	}
	return app, c.Close, nil
}
