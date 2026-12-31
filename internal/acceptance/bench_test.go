package acceptance_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/kernel"
)

func setup(b *testing.B) *kernel.App {
	b.Helper()
	a, err := build(nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := a.Close(); err != nil {
			b.Error(err)
		}
	})
	return a
}

func BenchmarkBuild(b *testing.B) {
	for b.Loop() {
		a, err := build(nil, nil)
		if err != nil {
			b.Fatal(err)
		}
		if err = a.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResolve(b *testing.B) {
	a := setup(b)
	for b.Loop() {
		s, err := di.Get[*orders](a.Container)
		if err != nil || s == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCommand(b *testing.B) {
	a := setup(b)
	ctx := b.Context()
	for b.Loop() {
		got, err := a.Call(ctx, "order", "42")
		if err != nil || got != "42" {
			b.Fatal(got, err)
		}
	}
}

func BenchmarkHTTP(b *testing.B) {
	a := setup(b)
	const body = `{"id":"42"}`
	req := httptest.NewRequest("POST", "/orders/42", nil)
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(body))
	for b.Loop() {
		req.Body = io.NopCloser(strings.NewReader(body))
		out := httptest.NewRecorder()
		a.HTTP.ServeHTTP(out, req)
		if out.Code != 200 || out.Body.String() != "42" {
			b.Fatal(out.Code, out.Body)
		}
	}
}

// Real HTTP/1.1, a single serial client, no request generation in the
// background. Quantiles describe at most the last 16384 completed exchanges.
func BenchmarkLoopback(b *testing.B) {
	a := setup(b)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(b.Context())
	done := make(chan error, 1)
	go func() { done <- httpserver.Serve(ctx, ln, a.HTTP, nil, 10*time.Second) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			b.Error(err)
		}
	}()
	base := "http://" + ln.Addr().String()
	c := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 15 * time.Second}
	defer c.CloseIdleConnections()
	if err := post(c, base, "42"); err != nil {
		b.Fatal(err)
	}
	window := make([]int64, 16384)
	n := 0
	for b.Loop() {
		start := time.Now()
		if err := post(c, base, "42"); err != nil {
			b.Fatal(err)
		}
		window[n%len(window)] = time.Since(start).Nanoseconds()
		n++
	}
	window = window[:min(n, len(window))]
	slices.Sort(window)
	for label, p := range map[string]int{"p50-ns": 50, "p95-ns": 95, "p99-ns": 99} {
		rank := (p*len(window) + 99) / 100
		b.ReportMetric(float64(window[rank-1]), label)
	}
}
