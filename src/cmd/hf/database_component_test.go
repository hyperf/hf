package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDatabaseStarterPools(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	// Use the repository's checksums to cache dependencies before going offline.
	if _, err := goOutput(".", "list", "-mod=readonly", "-deps", "../../components/database"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	t.Setenv("GONOPROXY", "none")
	root := filepath.Join(t.TempDir(), "shop")
	if err := run([]string{"new", "--with", "database", root, "example.org/shop"}); err != nil {
		t.Fatal(err)
	}
	const probe = `package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"example.org/shop/wired"
	component "github.com/hyperf/hf/src/components/database"
	"github.com/hyperf/hf/src/database"
	"github.com/hyperf/hf/src/di"
)

const writers, readers = "writer1:3306,writer2:3306", "round_robin(reader1:3306|reader1b:3306),reader2:3306"

func TestDatabasePools(t *testing.T) {
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CONFIG_DIR", "config")
	const dsn = "shop@tcp(127.0.0.1:3306)/shop"
	t.Setenv("HF_CFG__DATABASE__DSN", dsn)
	t.Setenv("HF_CFG__DATABASE__MAX_OPEN", "7")
	t.Run("single DSN", func(t *testing.T) { checkPools(t, dsn, false) })
	t.Run("writer and replicas", func(t *testing.T) {
		t.Setenv("HF_CFG__DATABASE__WRITE_ADDRS", writers)
		t.Setenv("HF_CFG__DATABASE__READ_ADDRS", readers)
		t.Setenv("HF_CFG__DATABASE__DIAL_TIMEOUT", "3s")
		t.Setenv("HF_CFG__DATABASE__READ_TIMEOUT", "3s")
		t.Setenv("HF_CFG__DATABASE__WRITE_TIMEOUT", "3s")
		checkPools(t, dsn, true)
	})
	t.Run("redacted error", func(t *testing.T) {
		t.Setenv("HF_CFG__DATABASE__DSN", "shop:private-dsn@tcp(127.0.0.1:3306)/shop")
		t.Setenv("HF_CFG__DATABASE__READ_ADDRS", "reader1:3306,private-host:bad")
		app, err := wired.Build()
		if app != nil { app.Close(); t.Fatal("accepted invalid read endpoint") }
		if err == nil || strings.Contains(err.Error(), "private-") { t.Fatal("expected a redacted error") }
	})
}

func checkPools(t *testing.T, dsn string, replicas bool) {
	t.Helper()
	app, err := wired.Build()
	if err != nil { t.Fatal(err) }
	defer app.Close()
	opts, err := di.Get[*component.Options](app.Container)
	if err != nil || opts.DSN != dsn || opts.MaxOpen != 7 { t.Fatal("database options", err) }
	conn, err := di.Get[*component.ConnectionOptions](app.Container)
	if err != nil { t.Fatal(err) }
	want := ""
	if replicas { want = "3s" }
	if conn.DialTimeout != want || conn.ReadTimeout != want || conn.WriteTimeout != want {
		t.Fatal("timeout overrides did not reach the connection options")
	}
	writer, err := di.Get[*sql.DB](app.Container)
	if err != nil { t.Fatal(err) }
	router, err := di.Get[*database.Router](app.Container)
	if err != nil { t.Fatal(err) }
	s := router.Session()
	if s.Primary() != writer { t.Fatal("router does not share the injected writer") }
	pools := []*sql.DB{writer}
	if replicas {
		if conn.WriteAddrs != writers || conn.ReadAddrs != readers { t.Fatal("missing endpoint overrides") }
		first := s.Reader().(*sql.DB)
		second := router.Session().Reader().(*sql.DB)
		if first == writer || second == writer || first == second || s.Reader() != first ||
			router.Session().Reader() != first { t.Fatal("expected two readers rotating by session") }
		pools = append(pools, first, second)
	} else if s.Reader() != writer {
		t.Fatal("single DSN must read from the writer")
	}
	// database/sql checks closure before cancellation. A canceled ping never dials.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for i, pool := range pools {
		if pool.Stats().MaxOpenConnections != 7 || !errors.Is(pool.PingContext(ctx), context.Canceled) {
			t.Fatalf("pool %d unavailable or incorrectly sized", i)
		}
	}
	if err := app.Close(); err != nil { t.Fatal(err) }
	for i, pool := range pools {
		if err := pool.PingContext(ctx); err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("pool %d survived shutdown", i)
		}
	}
}
`
	if err := os.WriteFile(filepath.Join(root, "database_test.go"), []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-mod=readonly", ".")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("database starter: %v\n%s", err, out)
	}
}
