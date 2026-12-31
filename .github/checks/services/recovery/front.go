package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hyperf/hf/discovery"
	events "github.com/hyperf/hf/event"
	"github.com/hyperf/hf/governance"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisjob"
	"github.com/hyperf/hf/rpc"
	"github.com/hyperf/hf/sentry"
	"github.com/hyperf/hf/telemetry"
	"github.com/hyperf/hf/web"
	"github.com/redis/go-redis/v9"
)

// The in-process ticket handoff controls broker timing. Job transitions and
// expiry remain real Redis operations via the public redisjob.Queue API.
type handoff struct {
	q         *redisjob.Queue
	confirmed *journal
}

func (d *handoff) Publish(ctx context.Context, m queue.Message) error {
	if e := d.q.Handle(ctx, m); e != nil {
		return e
	}
	d.confirmed.put(stamp{m.ID, time.Now().UnixNano()})
	return nil
}
func (*handoff) Consume(context.Context, queue.Handler) error {
	return errors.New("unexpected consumer")
}
func (*handoff) Close() error { return nil }

type pump struct {
	mu     sync.Mutex
	q      *redisjob.Queue
	paused bool
}

func (p *pump) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			p.mu.Lock()
			if !p.paused {
				_, e := p.q.Pump(ctx, 20)
				if e != nil && ctx.Err() == nil {
					panic(e)
				}
			}
			p.mu.Unlock()
		}
	}
}

type stamp struct {
	ID string
	At int64
}
type answer struct {
	ID, Class string
	Result    value
}
type counters struct {
	Jobs                         redisjob.Stats
	Sent, Dropped, Calls, Errors uint64
	Ring                         int
	Drops                        sentry.DropStats
}

func classify(err error) (int, string) {
	switch {
	case err == nil:
		return 200, "ok"
	case errors.Is(err, governance.ErrOpen):
		return 503, "open"
	case errors.Is(err, discovery.ErrNoNodes):
		return 503, "empty"
	case errors.Is(err, context.DeadlineExceeded):
		return 504, "timeout"
	case errors.Is(err, rpc.HTTPError(503)):
		return 502, "503"
	default:
		return 500, fmt.Sprintf("unexpected:%T", err)
	}
}
func frontend() {
	rdb := redis.NewClient(&redis.Options{Network: "unix", Addr: os.Getenv("REC_REDIS"), MaxRetries: -1, ContextTimeoutEnabled: true})
	defer rdb.Close()
	check := openLog("audit")
	driver := &handoff{confirmed: openLog("confirmed")}
	q, e := redisjob.New(redisjob.Config{Redis: rdb, Prefix: service, Driver: driver, Timeout: 400 * time.Millisecond, Lease: time.Second, Retention: 3 * time.Second, Attempts: 2, Handler: func(_ context.Context, m queue.Message) error {
		var id string
		if json.Unmarshal(m.Payload, &id) != nil || id != m.ID || m.Generation != 0 {
			return errors.New("bad audit payload")
		}
		check.put(stamp{m.ID, time.Now().UnixNano()})
		return nil
	}})
	fail(e)
	driver.q = q
	p := &pump{q: q}
	run, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go p.run(run, done)
	consul, e := discovery.NewConsul(discovery.Config{Endpoint: consulURL})
	fail(e)
	pool := discovery.New()
	sink, e := sentry.New(os.Getenv("REC_SENTRY"), "local", "recovery", 128)
	fail(e)
	calls := openLog("spans")
	rec := telemetry.NewRecorder(func(_ context.Context, s telemetry.CompletedSpan) {
		calls.put(s)
	})
	breaker, e := governance.NewBreaker(1, 250*time.Millisecond)
	fail(e)
	flow := openLog("gateway")
	c := &rpc.Client{Transport: monitored{http.DefaultTransport, openLog("rpc-wire")}, Timeout: 200 * time.Millisecond, Policy: governance.Policy{Attempts: 2, Backoff: 10 * time.Millisecond, Breaker: breaker}, Recorder: rec}
	read := func(r *http.Request) (web.Response, error) {
		id := r.PathValue("id")
		ctx := r.Context()
		if id == "" || id != r.Header.Get("X-Request-ID") {
			return web.Text(400, "id"), nil
		}
		sink.Count(ctx, "hf.recovery", 1)
		if strings.HasSuffix(id, "0") {
			msg, e := queue.NewMessage(id, "audit", id)
			if e != nil {
				return web.Response{}, e
			}
			if e = q.Publish(ctx, msg); e != nil {
				return web.Response{}, e
			}
		}
		flow.put(stamp{id, time.Now().UnixNano()})
		reply, e := c.CallWithPool(ctx, rpc.Call{Method: "catalog.read", Params: map[string]string{"id": id}, Idempotent: true}, pool, nil)
		flow.put(stamp{id, time.Now().UnixNano()})
		status, class := classify(e)
		a := answer{ID: id, Class: class}
		if e == nil {
			if err := json.Unmarshal(reply.Result, &a.Result); err != nil {
				return web.Response{}, err
			}
		}
		body, e := json.Marshal(a)
		return web.Text(status, string(body)), e
	}
	routes := make([]web.Route, 1000)
	for i := range routes {
		routes[i] = web.Route{Method: "GET", Pattern: fmt.Sprintf("/catalog/%d/{id}", i), Handle: func(*http.Request) (web.Response, error) { return web.Text(418, "unexpected route"), nil }}
	}
	routes[len(routes)-1].Handle = read
	reports := openLog("reports")
	signals := telemetry.NewReportingSignals(nil, func(ctx context.Context, f telemetry.Fault) {
		reports.put(struct{ ID, Role, Kind string }{f.Meta.RequestID, f.Role, f.Kind})
	})
	trace := func(next web.Handler) web.Handler {
		return func(r *http.Request) (web.Response, error) {
			ctx, e := telemetry.RequestContext(r)
			if e != nil {
				return web.Text(400, "correlation"), nil
			}
			return next(r.WithContext(ctx))
		}
	}
	app, e := web.NewServer(web.Options{Events: events.New(), Routes: routes, MaxJSONBytes: 8192, Global: []web.Middleware{trace, web.ReportFailures(signals)}})
	fail(e)
	mux := http.NewServeMux()
	mux.Handle("/", app)
	mux.HandleFunc("/_pump", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.paused = r.URL.Query().Get("pause") == "1"
		p.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("/_member", func(w http.ResponseWriter, r *http.Request) {
		fail(pool.Refresh(r.Context(), consul, service))
		n, e := pool.Next()
		if errors.Is(e, discovery.ErrNoNodes) {
			respond(w, "")
			return
		}
		fail(e)
		respond(w, n.URL)
	})
	mux.HandleFunc("/_job", func(w http.ResponseWriter, r *http.Request) {
		rec, e := q.Lookup(r.Context(), r.URL.Query().Get("id"))
		if errors.Is(e, redisjob.ErrNotFound) {
			respond(w, "missing")
			return
		}
		fail(e)
		respond(w, rec.State)
	})
	mux.HandleFunc("/_counts", func(w http.ResponseWriter, r *http.Request) {
		state, e := q.Stats(r.Context())
		fail(e)
		s, d := sink.Stats()
		spans := rec.Snapshot()
		respond(w, counters{state, s, d, spans.Calls, spans.Errors, len(spans.Spans), sink.DropStats()})
	})
	serve("front", mux, listen(), func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		return sink.Shutdown(ctx)
	})
}
