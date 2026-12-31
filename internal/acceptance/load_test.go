package acceptance_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hyperf/hf/contextx"
	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/kernel"
)

func verifyRelease(t *testing.T, m *monitor, hooks int) {
	t.Helper()
	if m.starts != hooks || m.stops != hooks {
		t.Fatalf("starts=%d stops=%d want %d", m.starts, m.stops, hooks)
	}
	if m.released.Load() != 1 || m.active.Load() != 0 {
		t.Fatalf("releases=%d active=%d", m.released.Load(), m.active.Load())
	}
	for _, file := range []*os.File{m.reader, m.writer} {
		if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("descriptor still usable: %v", err)
		}
	}
}

func TestAcceptanceRollback(t *testing.T) {
	const rounds = 8
	injected := errors.New("boot interrupted")
	for i := range rounds {
		m := new(monitor)
		bootErr := injected
		if i%2 == 1 {
			m.startError = injected
			bootErr = nil
		}
		a, err := build(m, bootErr)
		if a != nil || !errors.Is(err, injected) {
			t.Fatalf("failed boot: %v", err)
		}
		verifyRelease(t, m, i%2)
	}
	a, err := build(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := kernel.RunContext(t.Context(), a, []string{"order", "fresh"}, &out); err != nil || out.String() != "fresh\n" {
		t.Fatal(out.String(), err)
	}
	if _, err := a.Call(t.Context(), "order", "late"); err == nil {
		t.Fatal("accepted command after close")
	}
	t.Logf("boot failures=%d start failures=%d workers joined=%d closed pipe descriptors=%d rebuilt CLI ok", rounds/2, rounds/2, rounds, 2*rounds)
}

type listener struct {
	net.Listener
	closed chan struct{}
}

func (l *listener) Close() error {
	err := l.Listener.Close()
	close(l.closed)
	return err
}

// The two response phases use a single service instance. All hold-* requests
// must enter before shutdown, and are released only after the listener closes.
func exercise(t *testing.T, workers, repeats int) int {
	t.Helper()
	m := &monitor{entered: make(chan struct{}, workers), resume: make(chan struct{})}
	a, err := build(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		a.Close()
		t.Fatal(err)
	}
	l := &listener{ln, make(chan struct{})}
	ctx, cancel := context.WithCancel(contextx.New(t.Context()))
	defer cancel()
	if err := contextx.Set(ctx, "id", "parent"); err != nil {
		t.Fatal(err)
	}
	server := make(chan error, 1)
	go func() { server <- httpserver.Serve(ctx, l, a.HTTP, a.Close, 10*time.Second) }()
	resume := sync.OnceFunc(func() { close(m.resume) })
	defer resume()
	base := "http://" + l.Addr().String()
	c := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: workers, MaxConnsPerHost: workers}, Timeout: 15 * time.Second}
	defer c.CloseIdleConnections()
	if err := request(c, base, "panic", `{"id":"panic"}`, 500, "Internal Server Error"); err != nil {
		t.Fatal(err)
	}
	if err := request(c, base, "42", `{"id":"invalid"}`, 422, "invalid id"); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, workers)
	for w := range workers {
		go func() {
			for j := range repeats {
				id := strconv.Itoa(w*repeats + j)
				got, err := a.Call(ctx, "order", id)
				if err != nil || got != id {
					results <- fmt.Errorf("order %s returned %q, err=%v", id, got, err)
					return
				}
				if err = post(c, base, id); err != nil {
					results <- err
					return
				}
			}
			results <- nil
		}()
	}
	for range workers {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if contextx.Get(ctx, "id", nil) != "parent" {
		t.Fatal("parent scope overwritten")
	}
	for w := range workers {
		go func() { results <- post(c, base, "hold-"+strconv.Itoa(w)) }()
	}
	deadline := time.After(20 * time.Second)
	for range workers {
		select {
		case <-m.entered:
		case err := <-results:
			t.Fatalf("hold ended before drain: %v", err)
		case <-deadline:
			t.Fatal("stalled before drain")
		}
	}
	cancel()
	select {
	case <-l.closed:
	case <-deadline:
		t.Fatal("listener not closed")
	}
	if m.active.Load() != int64(workers) || m.released.Load() != 0 {
		t.Fatal("premature release")
	}
	resume()
	for range workers {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-server:
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline:
		t.Fatal("stalled while draining")
	}
	// Idempotence is part of the shutdown contract.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	verifyRelease(t, m, 1)
	// Only the panic reaches the service. The 422 exits in the route.
	if want := int64(workers*(2*repeats+1) + 1); m.calls.Load() != want {
		t.Fatalf("calls=%d want=%d", m.calls.Load(), want)
	}
	return int(m.calls.Load())
}

func descriptors() int {
	list, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(list)
}

func TestAcceptanceDrain(t *testing.T) {
	rounds, workers, repeats := 1, 4, 2
	if os.Getenv("M7_ACCEPTANCE") == "1" {
		rounds, workers, repeats = 6, 24, 24
	}
	exercise(t, 2, 1) // warm the network poller and HTTP transport machinery
	beforeG, beforeFD := runtime.NumGoroutine(), descriptors()
	calls := 0
	for range rounds {
		calls += exercise(t, workers, repeats)
	}
	t.Logf("rounds=%d concurrency=%d HTTP 200=%d injected 500=%d rejected 422=%d CLI ok=%d service calls=%d", rounds, workers, rounds*workers*(repeats+1), rounds, rounds, rounds*workers*repeats, calls)
	t.Logf("drained=%d workers joined=%d closed pipe descriptors=%d", rounds*workers, rounds, 2*rounds)
	// Process-wide samples are diagnostic. Only resources owned by the fixture
	// have deterministic lifetimes and are checked by verifyRelease.
	t.Logf("process sample goroutines %d -> %d, fds %d -> %d", beforeG, runtime.NumGoroutine(), beforeFD, descriptors())
}
