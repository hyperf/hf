package checkout

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/logger"
	"github.com/hyperf/hf/queue"
	"github.com/hyperf/hf/queue/redisstream"
	"github.com/hyperf/hf/queue/reliable"
	"github.com/hyperf/hf/rpc"
	"github.com/hyperf/hf/telemetry"
	"github.com/hyperf/hf/telemetry/otel"
	"github.com/hyperf/hf/telemetry/otlp"
	"github.com/redis/go-redis/v9"
)

const observedQueue = "hf:observed:receipts"

func observeRuntime(role string) (*telemetry.Recorder, http.Handler, func() error, error) {
	factory, err := logger.New(map[string]logger.Channel{"operations": {Writer: os.Stderr}})
	if err != nil {
		return nil, nil, nil, err
	}
	log, err := factory.Get("shop."+role, "operations")
	if err != nil {
		return nil, nil, nil, err
	}
	signals := telemetry.NewSignals(log)
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if endpoint == "" {
		return telemetry.NewRecorder(signals.Observe), signals.Prometheus(), func() error { return nil }, nil
	}
	exp, err := otlp.New(endpoint)
	if err != nil {
		return nil, nil, nil, err
	}
	provider, err := otel.NewProvider("shop."+role, exp)
	if err != nil {
		_ = exp.Shutdown(context.Background())
		return nil, nil, nil, err
	}
	closeProvider := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return provider.Shutdown(ctx)
	}
	return otel.NewRecorder(provider, signals.Observe), signals.Prometheus(), closeProvider, nil
}

func receiptOptions(rc *redis.Client) reliable.Config {
	return reliable.Config{Redis: rc, Prefix: observedQueue, Attempts: 3, Backoff: time.Second, Timeout: 2 * time.Second, Lease: 5 * time.Second, Retention: 24 * time.Hour}
}

func consumeReceipt(ctx context.Context, rc *redis.Client, rec *telemetry.Recorder) error {
	driver, err := redisstream.New(redisstream.Config{Client: rc, Stream: observedQueue + ":stream", Group: "receipts"})
	if err != nil {
		return err
	}
	defer driver.Close()
	opts := receiptOptions(rc)
	opts.Driver = driver
	opts.Handler = rec.JobHandler(func(ctx context.Context, m queue.Message) error {
		var row summary
		if m.Name != "receipt" || json.Unmarshal(m.Payload, &row) != nil || !validReceipt(row.ID) {
			return queue.ErrPermanent
		}
		_, err := telemetry.Measure(ctx, rec, "redis", "receipt.setnx", func(ctx context.Context) (bool, error) {
			return rc.SetNX(ctx, observedQueue+":result:"+m.ID, []byte(m.Payload), 24*time.Hour).Result()
		})
		return err
	})
	q, err := reliable.New(opts)
	if err != nil {
		return err
	}
	return q.Run(ctx, 50*time.Millisecond, 32)
}

func receiptRequest(p *policies, c *rpc.Client, q *reliable.Queue, rec *telemetry.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, err := telemetry.RequestContext(r)
		if err != nil {
			http.Error(w, "Invalid headers", 400)
			return
		}
		ctx, end := rec.Begin(ctx, "http", "POST receipt")
		outcome := "error"
		defer func() { end(outcome) }()
		w.Header().Set("X-Request-ID", telemetry.Current(ctx).RequestID)
		policy := p.active.Load() // Pin one immutable policy for the entire request.
		if !policy.enabled {
			http.Error(w, "Disabled", 503)
			return
		}
		id, err := validateOrderID(r.PathValue("id"))
		if err != nil {
			http.Error(w, "Invalid order", 400)
			return
		}
		ctx, cancel := context.WithTimeout(ctx, policy.timeout)
		defer cancel()
		row, err := rpc.Invoke[summaryRequest, summary](ctx, c, summaryMethod, summaryRequest{id}, true)
		if err != nil || row.ID != id {
			code := summaryStatus(err)
			http.Error(w, http.StatusText(code), code)
			return
		}
		job := rand.Text()
		_, err = telemetry.Measure(ctx, rec, "producer", "receipt.enqueue", func(ctx context.Context) (struct{}, error) {
			msg, e := telemetry.Job(ctx, job, "receipt", row)
			if e != nil {
				return struct{}{}, e
			}
			return struct{}{}, q.Publish(ctx, msg)
		})
		if err != nil {
			http.Error(w, "Delivery not confirmed", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if json.NewEncoder(w).Encode(map[string]string{"job": job, "version": policy.version}) == nil {
			outcome = "ok"
		}
	}
}

func receiptResult(rc *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("job")
		if len(id) < 26 || len(id) > 128 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			http.NotFound(w, r)
			return
		}
		b, err := rc.Get(r.Context(), observedQueue+":result:"+id).Bytes()
		if errors.Is(err, redis.Nil) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

//hyperf:command observe
func Observe(ctx context.Context, args []string, g *OrderRPC, db *sql.DB, rc *redis.Client) (output string, resultErr error) {
	if len(args) != 2 || !strings.HasPrefix(args[1], "127.0.0.1:") || (args[0] != "gateway" && args[0] != "orders" && args[0] != "worker") {
		return "", errors.New("usage: shop observe gateway|orders|worker 127.0.0.1:PORT")
	}
	role := args[0]
	rec, metrics, closeProvider, err := observeRuntime(role)
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, closeProvider()) }()
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics)
	var task func(context.Context) error
	switch role {
	case "gateway":
		if g.pool.Len() == 0 {
			return "", errors.New("set HF_RPC_NODES to the order service list")
		}
		c := g.client
		c.Recorder = rec
		p, e := loadPolicies(ctx, rec)
		if e != nil {
			return "", e
		}
		q, e := reliable.New(receiptOptions(rc))
		if e != nil {
			return "", e
		}
		mux.HandleFunc("POST /receipts/{id}", receiptRequest(p, &c, q, rec))
		mux.HandleFunc("GET /results/{job}", receiptResult(rc))
		mux.HandleFunc("/policy", p.control)
		task = func(ctx context.Context) error {
			return p.center.Run(ctx, p.interval, func(err error) {
				if !errors.Is(err, errBadPolicy) {
					_, end := rec.Begin(ctx, "config", "refresh")
					end("error")
				}
			})
		}
	case "orders":
		server, e := rpc.NewServer(2*time.Second, rec)
		if e != nil {
			return "", e
		}
		if err = registerSummary(server, db, rec); err != nil {
			return "", err
		}
		mux.Handle("/rpc", server)
	case "worker":
		task = func(ctx context.Context) error { return consumeReceipt(ctx, rc, rec) }
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp4", args[1])
	if err != nil {
		return "", err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	if task != nil {
		go func() {
			e := task(run)
			// Run can join a cancellation with a genuine queue failure.
			if run.Err() != nil && e == context.Canceled {
				e = nil
			}
			done <- e
			cancel()
		}()
	}
	fmt.Println("LISTEN", ln.Addr())
	err = httpserver.Serve(run, ln, mux, nil, 3*time.Second)
	cancel()
	if task != nil {
		err = errors.Join(err, <-done)
	}
	return "stopped", err
}
