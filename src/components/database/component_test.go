package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/hyperf/hf/src/config"
)

func settings(t *testing.T) *ConnectionOptions {
	t.Helper()
	raw := ConfigProvider()
	maps.Copy(raw, ConnectionDefaults())
	o, err := config.Decode[ConnectionOptions](config.New(map[string]any{"database": raw}), "database")
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestLegacyDialBudget(t *testing.T) {
	var called bool
	mysql.RegisterDialContext("hfprobe", func(ctx context.Context, _ string) (net.Conn, error) {
		called = true
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 8*time.Second || time.Until(deadline) > 9*time.Second {
			t.Errorf("dial budget %v", time.Until(deadline))
		}
		return nil, io.EOF
	})
	defer mysql.DeregisterDialContext("hfprobe")
	opts, err := config.Decode[Options](config.New(map[string]any{"database": ConfigProvider()}), "database")
	if err != nil {
		t.Fatal(err)
	}
	opts.DSN = "demo@hfprobe(unused)/demo?timeout=9s"
	db, closePool, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer closePool()
	if err := db.PingContext(t.Context()); err == nil || !called {
		t.Fatal("expected failed dial")
	}
}

func TestTimeoutPrecedence(t *testing.T) {
	o := settings(t)
	check := func(want ...time.Duration) {
		t.Helper()
		cfg, err := parseConfig(o)
		if err != nil {
			t.Fatal(err)
		}
		got := []time.Duration{cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout}
		if !slices.Equal(got, want) {
			t.Errorf("timeouts %v want %v", got, want)
		}
	}
	o.DSN = "user:pass?timeout=0s&readTimeout=0s@tcp(db:3306)/test"
	check(2*time.Second, 5*time.Second, 5*time.Second)
	o.DSN += "?timeout=9s&readTimeout=0s&writeTimeout=7s"
	check(9*time.Second, 0, 7*time.Second)
	o.DialTimeout, o.ReadTimeout, o.WriteTimeout = "0s", "1s", "2s"
	check(0, time.Second, 2*time.Second)
}

func TestInvalidSettings(t *testing.T) {
	for _, change := range []func(*ConnectionOptions){
		func(o *ConnectionOptions) { o.DSN = "private!" },
		func(o *ConnectionOptions) { o.DSN = "private@/db?strict=true" },
		func(o *ConnectionOptions) { o.DSN = "private@/db?timeout=-1s" },
		func(o *ConnectionOptions) { o.DialTimeout = "-1s" },
		func(o *ConnectionOptions) { o.ReadTimeout = "private" },
		func(o *ConnectionOptions) { o.WriteTimeout = "invalid" },
		func(o *ConnectionOptions) { o.WriteAddrs = "db:3306," },
		func(o *ConnectionOptions) { o.WriteAddrs = "pass@private:123" },
		func(o *ConnectionOptions) { o.WriteAddrs = "private:0" },
		func(o *ConnectionOptions) { o.DSN = "private@unix(/tmp/demo.sock)/db"; o.WriteAddrs = "db:3306" },
		func(o *ConnectionOptions) { o.MaxOpen = 0 },
	} {
		o := settings(t)
		change(o)
		if db, closeDB, err := OpenWriter(o); err == nil || db != nil || closeDB != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected writer: %v", err)
		}
	}
}

type connectFunc func(context.Context) (driver.Conn, error)

func (connectFunc) Driver() driver.Driver                              { return mysql.MySQLDriver{} }
func (f connectFunc) Connect(ctx context.Context) (driver.Conn, error) { return f(ctx) }

type testConn struct {
	driver.Conn
	closed int
}

func (c *testConn) Close() error { c.closed++; return nil }

func TestConnectBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, delay := range []time.Duration{0, 500 * time.Millisecond} {
			var seen []int
			first := connectFunc(func(ctx context.Context) (driver.Conn, error) {
				seen = append(seen, 1)
				until, ok := ctx.Deadline()
				if !ok || time.Until(until) != 500*time.Millisecond {
					t.Fatal("first candidate did not get half the budget")
				}
				if delay > 0 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, io.EOF
			})
			last := &testConn{}
			second := connectFunc(func(ctx context.Context) (driver.Conn, error) {
				seen = append(seen, 2)
				until, ok := ctx.Deadline()
				if !ok || time.Until(until) != time.Second-delay {
					t.Fatal("unused budget lost")
				}
				return last, nil
			})
			for _, rotate := range []bool{false, true} {
				seen = nil
				c := poolConnector{candidates: []driver.Connector{first, second}, timeout: 2 * time.Second, roundRobin: rotate}
				if rotate {
					// Start at the second address and wrap to the first.
					c.candidates[0], c.candidates[1] = second, first
					c.next.Store(1)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				got, err := c.Connect(ctx)
				cancel()
				if got != last || err != nil || !slices.Equal(seen, []int{1, 2}) {
					t.Fatalf("rotate=%t order=%v err=%v", rotate, seen, err)
				}
			}
		}
	})
}

func TestConnectCancellationAndRejection(t *testing.T) {
	second := connectFunc(func(context.Context) (driver.Conn, error) { t.Fatal("unexpected fallback"); return nil, nil })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	late := &testConn{}
	first := connectFunc(func(context.Context) (driver.Conn, error) { cancel(); return late, nil })
	c := poolConnector{candidates: []driver.Connector{first, second}, timeout: time.Second, roundRobin: true}
	if conn, err := c.Connect(ctx); conn != nil || !errors.Is(err, context.Canceled) || late.closed != 1 {
		t.Fatal(conn, err, late.closed)
	}
	c.candidates[0] = second
	if _, err := c.Connect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// The pre-canceled call above must not consume the second address.
	c.candidates[1] = connectFunc(func(context.Context) (driver.Conn, error) {
		return nil, &mysql.MySQLError{Number: 1045, Message: "private"}
	})
	_, err := c.Connect(t.Context())
	var denied *mysql.MySQLError
	if !errors.As(err, &denied) || denied.Number != 1045 || strings.Contains(err.Error(), "private") || errors.Is(err, ErrConnect) {
		t.Fatalf("authentication error: %v", err)
	}
	unavailable := connectFunc(func(context.Context) (driver.Conn, error) { return nil, fmt.Errorf("private: %w", io.EOF) })
	c.candidates = []driver.Connector{unavailable, unavailable}
	if _, err := c.Connect(t.Context()); !errors.Is(err, ErrConnect) || strings.Contains(err.Error(), "private") {
		t.Fatalf("connection error: %v", err)
	}
}

func TestRouterLifecycle(t *testing.T) {
	o := settings(t)
	o.WriteAddrs = "db1:3306,[::1]:3306"
	o.ReadAddrs = "db2:3306,db3:3306"
	writer, closeWriter, err := OpenWriter(o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeWriter()
	r, closeReaders, err := OpenRouter(writer, o)
	if err != nil {
		t.Fatal(err)
	}
	a, b := r.Session().Reader().(*sql.DB), r.Session().Reader().(*sql.DB)
	if a == b || a == writer || b == writer || r.Session().Reader() != a || r.Session().Primary() != writer {
		t.Fatal("wrong routing")
	}
	for _, db := range []*sql.DB{a, b, writer} {
		if db.Stats().MaxOpenConnections != o.MaxOpen || db.Stats().OpenConnections != 0 {
			t.Fatal("pool was dialed or misconfigured")
		}
	}
	if err := closeReaders(); err != nil {
		t.Fatal(err)
	}
	if err := closeReaders(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, db := range []*sql.DB{a, b} {
		if err := db.PingContext(ctx); err == nil || errors.Is(err, context.Canceled) {
			t.Fatal("reader still open")
		}
	}
	if !errors.Is(writer.PingContext(ctx), context.Canceled) {
		t.Fatal("router closed writer")
	}
}

type tracedPool struct {
	driver.Connector
	onClose func()
}

func (p tracedPool) Close() error { p.onClose(); return nil }

func TestReaderCleanup(t *testing.T) {
	for _, fail := range []bool{true, false} {
		o := settings(t)
		o.ReadAddrs = "round_robin(r1:3306|r1b:3306),r2:3306,r3:3306"
		var closed []string
		open := func(o *ConnectionOptions, addrs []string, roundRobin bool) (*sql.DB, error) {
			if fail && addrs[0] == "r3:3306" {
				return nil, errConfig
			}
			c, err := newConnector(o, addrs)
			if err != nil {
				t.Fatal(err)
			}
			if roundRobin != (addrs[0] == "r1:3306") || (roundRobin && len(c.candidates) != 2) {
				t.Fatal("lost reader alternatives")
			}
			return sql.OpenDB(tracedPool{c, func() { closed = append(closed, addrs[0]) }}), nil
		}
		r, release, err := openRouter(new(sql.DB), o, open)
		want := []string{"r2:3306", "r1:3306"}
		if fail {
			if r != nil || release != nil || !errors.Is(err, errConfig) {
				t.Fatal("partial initialization", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if release() != nil || release() != nil {
				t.Fatal("close failed")
			}
			want = append([]string{"r3:3306"}, want...)
		}
		if !slices.Equal(closed, want) {
			t.Fatalf("closed %v, want %v", closed, want)
		}
	}
}

func TestUnavailableServer(t *testing.T) {
	for _, code := range []uint16{1040, 1053} {
		busy := connectFunc(func(context.Context) (driver.Conn, error) {
			return nil, &mysql.MySQLError{Number: code, Message: "private"}
		})
		last := &testConn{}
		ready := connectFunc(func(context.Context) (driver.Conn, error) { return last, nil })
		c := poolConnector{candidates: []driver.Connector{busy, ready}}
		if got, err := c.Connect(t.Context()); err != nil || got != last {
			t.Errorf("%d: expected next candidate, got %v", code, err)
		}
		c.candidates[1] = busy
		if _, err := c.Connect(t.Context()); !errors.Is(err, ErrConnect) {
			t.Errorf("%d: expected ErrConnect, got %v", code, err)
		}
	}
}
