package acceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/contextx"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/event"
	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/invocation"
	"github.com/hyperf/hf/kernel"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/rpc"
	"github.com/hyperf/hf/web"
)

// Constant memory per load generator. Each power of two spans 16 buckets.
// Latencies are nanoseconds. Return the inclusive upper bound of the bucket
// containing the nearest-rank percentile, after merging all workers.
type latency [16 * 64]int64

func (h *latency) observe(d time.Duration) {
	n := max(uint64(d), 1)
	power := bits.Len64(n) - 1
	// Keep the five highest bits, including the leading one.
	top := (n << (63 - power)) >> 59
	h[power*16+int(top)-16]++
}

func (h *latency) upper(count, percentile int64) int64 {
	rank := (count*percentile + 99) / 100
	for i, n := range h {
		if rank -= n; rank <= 0 {
			return (int64(17+i%16)<<(i/16) - 1) / 16
		}
	}
	panic("missing latency observations")
}

type soakApp struct {
	monitor
	opened, closed atomic.Int64
	kernel         *kernel.App
	rpc            *rpc.Server
	jobs           *queue.Worker
	url            string
	client         *http.Client
}

func newSoakApp(t *testing.T, maxWorkers int) (*soakApp, net.Listener) {
	t.Helper()
	s := new(soakApp)
	scoped := di.NewScoped(func(ctx context.Context) (int64, func() error, error) {
		return s.opened.Add(1), func() error {
			if ctx.Err() != nil {
				s.closed.Add(1)
			}
			return nil
		}, nil
	})
	bus, err := event.NewNamed(nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := func(r *di.Registry) error {
		return di.Provide(r, func(c *di.Container) (*orders, error) {
			return &orders{&s.monitor}, s.acquire(c)
		})
	}
	s.kernel, err = kernel.Build(config.New(nil), bus, []di.Provider{provider}, func(a *kernel.App) error {
		svc, err := di.Get[*orders](a.Container)
		if err != nil {
			return err
		}
		echo := func(ctx context.Context, kind invocation.Kind, id string) (string, error) {
			info, ok := invocation.Current(ctx)
			first, e1 := scoped.Get(ctx)
			second, e2 := scoped.Get(ctx)
			if !ok || info.Kind != kind || first != second || e1 != nil || e2 != nil {
				return "", errors.New("unexpected invocation or scoped dependency")
			}
			return svc.echo(ctx, id)
		}
		a.Commands["order"] = func(ctx context.Context, args []string) (string, error) {
			return echo(ctx, invocation.Command, args[0])
		}
		a.Routes = []web.Route{{Method: "POST", Pattern: "/orders/{id}", Handle: func(r *http.Request) (web.Response, error) {
			id := r.PathValue("id")
			if value, ok := web.Inputs(r).Post("id"); !ok || value != id {
				return web.Text(422, "invalid id"), nil
			}
			got, err := echo(r.Context(), invocation.HTTP, id)
			return web.Text(200, got), err
		}}}
		s.rpc, err = rpc.NewServer(10*time.Second, nil)
		if err != nil {
			return err
		}
		if err = s.rpc.Handle("/order", func(ctx context.Context, raw json.RawMessage) (any, error) {
			var params struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &params); err != nil {
				return nil, err
			}
			return echo(ctx, invocation.RPC, params.ID)
		}); err != nil {
			return err
		}
		registry := new(queue.Registry)
		if err = queue.Register(registry, "order", func(ctx context.Context, id, input string) error {
			got, err := echo(ctx, invocation.Job, input)
			if err != nil || got != id {
				return fmt.Errorf("job response %q for %q, error %v", got, id, err)
			}
			return nil
		}); err != nil {
			return err
		}
		s.jobs, err = queue.NewWorker(registry, queue.Policy{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		s.kernel.Close()
		t.Fatal(err)
	}
	s.url = "http://" + ln.Addr().String()
	s.client = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: maxWorkers, MaxConnsPerHost: maxWorkers}, Timeout: 10 * time.Second}
	return s, ln
}

type timings [4]latency

func (s *soakApp) cycle(ctx context.Context, id string, h *timings) error {
	start := time.Now()
	if err := post(s.client, s.url, id); err != nil {
		return err
	}
	h[0].observe(time.Since(start))
	start = time.Now()
	if got, err := s.kernel.Call(ctx, "order", id); err != nil || got != id {
		return fmt.Errorf("command response %q for %q, error %v", got, id, err)
	}
	h[1].observe(time.Since(start))
	start = time.Now()
	quoted := `"` + id + `"`
	reply := s.rpc.Dispatch(ctx, []byte(`{"jsonrpc":"2.0","method":"/order","id":`+quoted+`,"params":{"id":`+quoted+`}}`))
	if reply.Failure != nil || string(reply.ID) != quoted || string(reply.Result) != quoted {
		return fmt.Errorf("RPC response %s for %q, error %v", reply.Result, id, reply.Failure)
	}
	h[2].observe(time.Since(start))
	start = time.Now()
	if err := s.jobs.Handle(ctx, queue.Message{ID: id, Name: "order", Payload: json.RawMessage(quoted)}); err != nil {
		return err
	}
	h[3].observe(time.Since(start))
	return nil
}

type sample struct {
	Goroutines int    `json:"goroutines"`
	FD         int    `json:"fd"`
	Heap       uint64 `json:"heap_bytes"`
}

func snapshot() sample {
	// Drop pool buffers, including the previous GC cycle's victim cache.
	runtime.GC()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return sample{runtime.NumGoroutine(), descriptors(), mem.HeapAlloc}
}

type phase struct {
	sample
	Round   int                 `json:"round"`
	Workers int                 `json:"workers"`
	Elapsed float64             `json:"seconds"`
	Cycles  int64               `json:"cycles"`
	Rate    float64             `json:"calls_per_second"`
	Latency map[string][3]int64 `json:"p50_p95_p99_ns"`
	Opened  int64               `json:"scopes_opened_total"`
	Closed  int64               `json:"scopes_closed_total"`
}

func emit(t *testing.T, label string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("M18_%s %s", label, b)
}

func (s *soakApp) load(t *testing.T, ctx context.Context, round, workers int, seconds time.Duration, wave int) phase {
	t.Helper()
	// A panic after entering the shared service and a route-level rejection
	// are expected. Neither is counted toward successful throughput.
	if err := request(s.client, s.url, "panic", `{"id":"panic"}`, 500, "Internal Server Error"); err != nil {
		t.Fatal(err)
	}
	if err := request(s.client, s.url, "42", `{"id":"wrong"}`, 422, "invalid id"); err != nil {
		t.Fatal(err)
	}

	type worker struct {
		cycles int64
		h      timings
		err    error
	}
	results := make([]worker, workers)
	prefix := strconv.Itoa(wave) + "-"
	var wg, armed sync.WaitGroup
	armed.Add(workers)
	var stop atomic.Bool
	ready := make(chan struct{})
	var deadline time.Time
	for i := range workers {
		wg.Go(func() {
			result := &results[i]
			armed.Done()
			<-ready
			for time.Now().Before(deadline) && !stop.Load() {
				id := prefix + strconv.FormatInt(int64(i)+result.cycles*int64(workers), 10)
				if err := s.cycle(ctx, id, &result.h); err != nil {
					result.err = err
					stop.Store(true)
					return
				}
				result.cycles++
			}
		})
	}
	armed.Wait()
	start := time.Now()
	deadline = start.Add(seconds)
	close(ready)
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	var totals timings
	p := phase{Round: round, Workers: workers, Elapsed: elapsed, Latency: make(map[string][3]int64)}
	for i := range results {
		r := &results[i]
		if r.err != nil {
			t.Fatalf("round %d concurrency %d worker %d unexpected failure: %v", round, workers, i, r.err)
		}
		if r.cycles == 0 {
			t.Fatalf("worker %d completed no cycles", i)
		}
		p.Cycles += r.cycles
		for k := range totals {
			for b, n := range r.h[k] {
				totals[k][b] += n
			}
		}
	}
	for k, key := range []string{"http", "command", "rpc", "job"} {
		h := &totals[k]
		p.Latency[key] = [3]int64{h.upper(p.Cycles, 50), h.upper(p.Cycles, 95), h.upper(p.Cycles, 99)}
	}
	p.Rate = float64(p.Cycles*4) / elapsed
	s.client.CloseIdleConnections()
	p.sample = snapshot()
	p.Opened, p.Closed = s.opened.Load(), s.closed.Load()
	return p
}

func soakInt(t *testing.T, v string, limit int) int {
	t.Helper()
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > limit {
		t.Fatalf("expected integer 1..%d, got %q", limit, v)
	}
	return n
}

func TestM18Soak(t *testing.T) {
	if os.Getenv("M18_SOAK") != "1" {
		t.Skip("enable with .github/checks/core/soak.sh")
	}
	seconds := soakInt(t, os.Getenv("M18_SECONDS"), 86400)
	rounds := soakInt(t, os.Getenv("M18_ROUNDS"), 1000)
	var levels []int
	for _, v := range strings.Split(os.Getenv("M18_WORKERS"), ",") {
		levels = append(levels, soakInt(t, v, 256))
	}
	if len(levels) > 16 || rounds*len(levels)*seconds > 86400 {
		t.Fatal("use at most 16 concurrency levels and 24h of load")
	}
	t.Logf("M18_CONFIG seconds=%d workers=%v rounds=%d GOMAXPROCS=%d race=%s", seconds, levels, rounds, runtime.GOMAXPROCS(0), os.Getenv("M18_RACE"))
	before := snapshot()
	emit(t, "BEFORE", before)
	s, ln := newSoakApp(t, slices.Max(levels))
	ctx, cancel := context.WithCancel(contextx.New(t.Context()))
	server := make(chan error, 1)
	go func() { server <- httpserver.Serve(ctx, ln, s.kernel.HTTP, s.kernel.Close, 10*time.Second) }()
	shutdown := sync.OnceFunc(func() {
		s.client.CloseIdleConnections()
		cancel()
		select {
		case err := <-server:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("server did not drain")
		}
	})
	defer shutdown()
	if err := contextx.Set(ctx, "id", "parent"); err != nil {
		t.Fatal(err)
	}
	if err := s.cycle(ctx, "warmup", new(timings)); err != nil {
		t.Fatal(err)
	}
	s.client.CloseIdleConnections()
	emit(t, "BASE", snapshot())
	var cycles int64
	var waves int
	for round := 1; round <= rounds; round++ {
		for _, workers := range levels {
			waves++
			p := s.load(t, ctx, round, workers, time.Duration(seconds)*time.Second, waves)
			cycles += p.Cycles
			emit(t, "WAVE", p)
			want := 4 + 4*cycles + int64(waves)
			if p.Opened != want || p.Closed != want || s.calls.Load() != want || s.active.Load() != 0 ||
				s.released.Load() != 0 || contextx.Get(ctx, "id", nil) != "parent" {
				t.Fatalf("expected %d scopes and service calls, observed %d calls, active %d", want, s.calls.Load(), s.active.Load())
			}
		}
	}
	shutdown()
	verifyRelease(t, &s.monitor, 0)
	after := snapshot()
	emit(t, "AFTER", after)
	if after.Goroutines > before.Goroutines+8 || before.FD >= 0 && (after.FD < 0 || after.FD > before.FD+8) || after.Heap > before.Heap+(32<<20) {
		t.Fatal("process resource growth exceeded smoke-test bounds")
	}
	t.Logf("M18_OK waves=%d cycles=%d measured_calls=%d rejected_422=%d injected_500=%d unexpected_errors=0 scopes_opened=%d scopes_closed=%d workers_joined=1 closed_pipe_fds=2", waves, cycles, 4*cycles, waves, waves, s.opened.Load(), s.closed.Load())
}
