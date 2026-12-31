package checkout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hyperf/hf/data"
	"github.com/hyperf/hf/discovery"
	"github.com/hyperf/hf/governance"
	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/rpc"
	"github.com/hyperf/hf/telemetry"
)

const summaryMethod = "/order/summary"

type summaryRequest struct {
	ID string `json:"id"`
}
type summary struct {
	ID      string `json:"id"`
	Amount  string `json:"amount"`
	Version int    `json:"version"`
}

func registerSummary(server *rpc.Server, db *sql.DB, rec *telemetry.Recorder) error {
	return rpc.Register(server, summaryMethod, func(ctx context.Context, in summaryRequest) (summary, error) {
		id, err := validateOrderID(in.ID)
		if err != nil {
			return summary{}, err
		}
		row, err := telemetry.Measure(ctx, rec, "sql", "order.read", func(ctx context.Context) (*data.Record, error) { return data.Read(ctx, db, id) })
		if err != nil {
			return summary{}, err
		}
		if row == nil {
			return summary{}, &rpc.Error{Code: 404, Message: "Order not found"}
		}
		return summary{row.ID, row.Amount, row.Version}, nil
	})
}

func (g *OrderRPC) listener(ctx context.Context, address string) (net.Listener, error) {
	if g.registry == nil {
		return nil, errors.New("set HF_RPC_CONSUL or HF_RPC_NACOS")
	}
	if !strings.HasPrefix(address, "127.0.0.1:") {
		return nil, errors.New("use a loopback listener")
	}
	return new(net.ListenConfig).Listen(ctx, "tcp4", address)
}

//hyperf:command rpc-serve
func RPCServe(ctx context.Context, args []string, g *OrderRPC) (string, error) {
	if len(args) != 2 {
		return "", errors.New("usage: shop rpc-serve 127.0.0.1:PORT INSTANCE")
	}
	ln, err := g.listener(ctx, args[0])
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.Handle("/rpc", g.server)
	mux.Handle("/metrics", g.traces.Prometheus())

	// Keep serving during withdrawal. Once the registry has acknowledged it,
	// drain active requests before the application closes its database.
	run, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	served := make(chan error, 1)
	go func() { served <- httpserver.Serve(run, ln, mux, nil, 3*time.Second) }()
	reg, err := discovery.RegisterScoped(ctx, g.registry, discovery.Instance{
		Service: "orders", ID: args[1], Node: discovery.Node{URL: "http://" + ln.Addr().String() + "/rpc", Weight: 1},
	})
	if err != nil {
		stop()
		return "", errors.Join(err, <-served)
	}
	fmt.Println("LISTEN", ln.Addr())
	select {
	case err := <-served:
		return "", errors.Join(err, reg.Close())
	case <-reg.Done():
	}
	err = reg.Close()
	stop()
	return "stopped", errors.Join(err, <-served)
}

func summaryStatus(err error) int {
	var remote *rpc.Error
	code := http.StatusBadGateway
	switch {
	case errors.Is(err, discovery.ErrNoNodes), errors.Is(err, governance.ErrOpen), errors.Is(err, governance.ErrLimited):
		code = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	case errors.As(err, &remote):
		switch remote.Code {
		case 404:
			code = http.StatusNotFound
		case rpc.Timeout:
			code = http.StatusGatewayTimeout
		}
	}
	return code
}

func (g *OrderRPC) gateway(w http.ResponseWriter, r *http.Request) {
	id, err := validateOrderID(r.PathValue("id"))
	md := telemetry.Meta{RequestID: r.Header.Get("X-Request-ID"), Traceparent: r.Header.Get("Traceparent")}
	if err != nil || !md.Valid() || len(r.Header.Values("X-Request-ID")) > 1 || len(r.Header.Values("Traceparent")) > 1 {
		http.Error(w, "Invalid request", 400)
		return
	}
	ctx, end := g.traces.Begin(telemetry.With(r.Context(), md), "gateway", summaryMethod)
	outcome := "error"
	defer func() { end(outcome) }()
	w.Header().Set("X-Request-ID", telemetry.Current(ctx).RequestID)
	value, err := rpc.Invoke[summaryRequest, summary](ctx, &g.client, summaryMethod, summaryRequest{id}, true)
	if err != nil || value.ID != id {
		code := summaryStatus(err)
		http.Error(w, http.StatusText(code), code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if json.NewEncoder(w).Encode(value) == nil {
		outcome = "ok"
	}
}

func (g *OrderRPC) follow(ctx context.Context) error {
	if c, ok := g.registry.(*discovery.Consul); ok {
		return c.Watch(ctx, "orders", g.pool, 2*time.Second, nil)
	}
	// Nacos v1 uses periodic full snapshots. Retry a failed poll without
	// discarding healthy addresses. An authoritative empty result drains them.
	for {
		_ = g.pool.Watch(ctx, g.registry, "orders", time.Second)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

//hyperf:command rpc-gateway
func RPCGateway(ctx context.Context, args []string, g *OrderRPC) (string, error) {
	if len(args) != 1 {
		return "", errors.New("usage: shop rpc-gateway 127.0.0.1:PORT")
	}
	ln, err := g.listener(ctx, args[0])
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", g.gateway)
	mux.Handle("/metrics", g.traces.Prometheus())
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
		n := g.pool.Len()
		if n == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		fmt.Fprintln(w, n)
	})
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- g.follow(run); stop() }()
	fmt.Println("LISTEN", ln.Addr())
	err = httpserver.Serve(run, ln, mux, nil, 3*time.Second)
	stop()
	watchErr := <-done
	if errors.Is(watchErr, context.Canceled) {
		watchErr = nil
	}
	return "stopped", errors.Join(err, watchErr)
}
