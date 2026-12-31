package poolguard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLabGuard(t *testing.T) {
	for _, dsn := range []string{
		"",
		"m3:pass@tcp(127.0.0.1:3306)/m3test",
		"m3:pass@tcp(127.0.0.1:13306)/other",
		"other:pass@tcp(127.0.0.1:13306)/m3test",
		"m3:pass@tcp(192.0.2.1:13306)/m3test",
	} {
		if _, err := labDSN(dsn); err == nil {
			t.Error("expected a fixture rejection")
		}
	}
	if _, err := labDSN("m3:test@tcp(127.0.0.1:13306)/m3test"); err != nil {
		t.Error(err)
	}
	if _, err := Probe(context.Background(), ""); err == nil {
		t.Fatal("expected a required deadline")
	}
}

func TestTenantGuard(t *testing.T) {
	if err := WithTenant(context.Background(), nil, "", nil); err == nil {
		t.Fatal("expected invalid tenant scope")
	}
}

func TestLegacySession(t *testing.T) {
	// Existing clients can use the named interface as a DI key and open
	// the MySQL driver that the probe has always registered.
	if got := reflect.TypeFor[Session]().PkgPath(); got != "github.com/hyperf/hf/poolguard" {
		t.Fatalf("legacy Session moved to %s", got)
	}
	if !slices.Contains(sql.Drivers(), "mysql") {
		t.Fatal("missing legacy MySQL driver registration")
	}
	db, err := sql.Open("mysql", "m3@tcp(127.0.0.1:13306)/m3test")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := WithTenant(ctx, db, "shop", nil); err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("nil callback must be rejected before checkout, got %v", err)
	}
	if err := WithTenant(ctx, db, "shop", func(Session) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("valid callback should reach checkout, got %v", err)
	}
}

func TestRealServer(t *testing.T) {
	dsn := os.Getenv("M3_POOL_TEST_DSN")
	if dsn == "" {
		t.Skip("set M3_POOL_TEST_DSN for isolated live tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	got, err := Probe(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Passed != 8 || len(got.Cases) != 8 {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestConcurrentLeases(t *testing.T) {
	dsn := os.Getenv("M3_POOL_TEST_DSN")
	if dsn == "" {
		t.Skip("set M3_POOL_TEST_DSN for isolated live tests")
	}
	cfg, err := labDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := single(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			key := fmt.Sprintf("tenant-%d", i)
			err := WithTenant(ctx, db, key, func(c Session) error {
				_, inside, e := readScope(ctx, c)
				if e != nil {
					return e
				}
				if !inside.Valid || inside.String != key {
					return fmt.Errorf("got %q, expected %q", inside.String, key)
				}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if s := db.Stats(); s.InUse != 0 {
		t.Fatal("leaked connection")
	}
	// Hold both sessions concurrently to avoid inspecting the same idle slot twice.
	ids := map[uint64]bool{}
	for range 2 {
		c, e := db.Conn(ctx)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		id, v, e := readScope(ctx, c)
		if e != nil {
			t.Fatal(e)
		}
		if ids[id] || v.Valid {
			t.Fatal("unexpected id reuse or tenant leakage")
		}
		ids[id] = true
	}
}

func TestClearFailure(t *testing.T) {
	dsn := os.Getenv("M3_POOL_TEST_DSN")
	if dsn == "" {
		t.Skip("set M3_POOL_TEST_DSN for isolated live tests")
	}
	cfg, err := labDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var count atomic.Int32
	wire := make(chan net.Conn, 1)
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e == nil && count.Add(1) == 1 {
			wire <- c
		}
		return c, e
	}
	db, err := single(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var before uint64
	err = WithTenant(ctx, db, "dana", func(c Session) error {
		var e error
		before, e = readID(ctx, c)
		if e != nil {
			return e
		}
		return (<-wire).Close()
	})
	if err == nil || !strings.Contains(err.Error(), "tenant clear failed") {
		t.Fatalf("expected clear error, got %v", err)
	}
	after, v, e := readScope(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	if before == after || v.Valid || db.Stats().InUse != 0 {
		t.Fatal("failed cleanup leaked a session")
	}
}
