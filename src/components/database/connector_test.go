package database

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// The driver's default logger captures stderr at package initialization.
func TestHandshakeDiagnostics(t *testing.T) {
	if os.Getenv("HF_TEST_MYSQL_HANDSHAKE") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHandshakeDiagnostics$")
		cmd.Env = append(os.Environ(), "HF_TEST_MYSQL_HANDSHAKE=1")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if out, err := cmd.Output(); err != nil || stderr.Len() != 0 {
			t.Fatalf("handshake probe: %v\n%s stderr: %s", err, out, stderr.Bytes())
		}
		return
	}

	// TCP connects, but the listener never sends a MySQL greeting.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	logger := mysql.NewConfig().Logger
	o := settings(t)
	o.DSN, o.ReadAddrs, o.ReadTimeout = "tcp("+addr+")/test", addr, "50ms"
	w, closeWriter, err := OpenWriter(o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeWriter()
	r, closeReaders, err := OpenRouter(w, o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReaders()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, db := range []*sql.DB{w, r.Session().Reader().(*sql.DB)} {
		if err := db.PingContext(ctx); !errors.Is(err, ErrConnect) {
			t.Fatalf("handshake: %v", err)
		}
	}
	if mysql.NewConfig().Logger != logger {
		t.Fatal("changed the global MySQL logger")
	}
}

func TestReadPoolRoundRobin(t *testing.T) {
	var mu sync.Mutex
	var order string
	busy := func(name string) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				mu.Lock()
				order += name
				mu.Unlock()
				// MySQL 1040 forces fallback without sending credentials.
				conn.Write([]byte{7, 0, 0, 0, 0xff, 0x10, 0x04, 'b', 'u', 's', 'y'})
				conn.Close()
			}
		}()
		return ln.Addr().String()
	}
	a, b, c := busy("A"), busy("B"), busy("C")
	o := settings(t)
	o.MaxOpen, o.MaxIdle = 1, 0
	o.WriteAddrs = a + "," + b
	pair := a + "|" + b
	o.ReadAddrs = "round_robin(" + pair + ")," + pair + ",round_robin(" + pair + "|" + c + ")"
	w, closeWriter, err := OpenWriter(o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeWriter()
	r, closeReaders, err := OpenRouter(w, o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReaders()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	check := func(pool *sql.DB, count int, want string) {
		t.Helper()
		if pool.Stats().MaxOpenConnections != 1 {
			t.Fatal("expected a single connection slot")
		}
		for range count {
			if err := pool.PingContext(ctx); !errors.Is(err, ErrConnect) {
				t.Fatal(err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if order != want {
			t.Fatalf("got %s, want %s", order, want)
		}
		order = ""
	}
	check(r.Session().Reader().(*sql.DB), 4, "ABBAABBA")
	check(r.Session().Reader().(*sql.DB), 2, "ABAB")
	check(r.Session().Reader().(*sql.DB), 3, "ABCBCACAB")
	check(w, 2, "ABAB")
}

func TestRoundRobinReuse(t *testing.T) {
	var order string
	ready := func(name string) driver.Connector {
		return connectFunc(func(context.Context) (driver.Conn, error) {
			order += name
			return &testConn{}, nil
		})
	}
	db := sql.OpenDB(&poolConnector{
		candidates: []driver.Connector{ready("A"), ready("B"), ready("C")},
		roundRobin: true,
	})
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for range 3 {
		if err := db.PingContext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if order != "A" || db.Stats().Idle != 1 {
		t.Fatalf("expected reuse of A, got %q", order)
	}
	db.SetMaxIdleConns(0)
	for range 3 {
		if err := db.PingContext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if order != "ABCA" || db.Stats().OpenConnections != 0 {
		t.Fatalf("unexpected rotation %q", order)
	}
}

func TestRoundRobinConcurrent(t *testing.T) {
	var counts [3]atomic.Int32
	c := poolConnector{roundRobin: true}
	for i := range counts {
		c.candidates = append(c.candidates, connectFunc(func(context.Context) (driver.Conn, error) {
			counts[i].Add(1)
			return &testConn{}, nil
		}))
	}
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			conn, err := c.Connect(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		})
	}
	wg.Wait()
	for i := range counts {
		if got := counts[i].Load(); got != 10 {
			t.Errorf("candidate %d got %d connections, want 10", i, got)
		}
	}
}

func TestInvalidRoundRobin(t *testing.T) {
	o := settings(t)
	for _, entry := range []string{
		"round_robin()", "round_robin(a:3306|)", "round_robin(a:3306|b:3306",
		"round_robin(a:3306,b:3306)", "round_robin(a:3306)|b:3306",
	} {
		o.ReadAddrs = "r:3306," + entry
		if r, release, err := OpenRouter(new(sql.DB), o); r != nil || release != nil || !errors.Is(err, errConfig) {
			t.Errorf("unexpected result for %q: %v", entry, err)
		}
	}
	o.WriteAddrs = "round_robin(a:3306|b:3306)"
	if w, release, err := OpenWriter(o); w != nil || release != nil || !errors.Is(err, errConfig) {
		t.Errorf("unexpected writer result: %v", err)
	}
}
