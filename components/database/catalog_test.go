package database_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-sql-driver/mysql"
	dbcomponent "github.com/hyperf/hf/components/database"
	"github.com/hyperf/hf/data"
	"github.com/hyperf/hf/database"
)

// Count application queries independently of the router's GTID probes.
type catalogSource struct {
	name  string
	read  func(context.Context) error
	calls int
}

func (c *catalogSource) Driver() driver.Driver                        { return nil }
func (c *catalogSource) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *catalogSource) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (c *catalogSource) Close() error                                 { return nil }
func (c *catalogSource) Begin() (driver.Tx, error)                    { return c, nil }
func (c *catalogSource) Commit() error                                { return nil }
func (c *catalogSource) Rollback() error                              { return nil }
func (c *catalogSource) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(q, "GTID_SUBSET"):
		return &catalogRow{true}, nil
	case strings.Contains(q, "@@GLOBAL.gtid_mode"):
		return &catalogRow{"ON", "source", "set", false}, nil
	case q != "SELECT name FROM hf_catalog WHERE id = ?" || len(args) != 1 || args[0].Value != int64(42):
		return nil, errors.New("unexpected catalog query")
	}
	c.calls++
	if c.read != nil {
		if err := c.read(ctx); err != nil {
			return nil, err
		}
	}
	if c.name == "" {
		return &catalogRow{}, nil
	}
	return &catalogRow{c.name}, nil
}

type catalogRow []driver.Value

func (r *catalogRow) Columns() []string { return make([]string, len(*r)) }
func (r *catalogRow) Close() error      { return nil }
func (r *catalogRow) Next(dst []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	copy(dst, *r)
	*r = nil
	return nil
}

func catalogRouter(t *testing.T, writer, reader *catalogSource) *database.Router {
	t.Helper()
	w := sql.OpenDB(writer)
	t.Cleanup(func() { w.Close() })
	var readers []*sql.DB
	if reader != nil {
		r := sql.OpenDB(reader)
		t.Cleanup(func() { r.Close() })
		readers = append(readers, r)
	}
	router, err := database.NewRouter(w, readers...)
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func TestCatalogName(t *testing.T) {
	denied := &mysql.MySQLError{Number: 1142}
	syntax := &mysql.MySQLError{Number: 1064}
	for _, tc := range []struct {
		label, replica string
		err            error
		confirm        bool
		want           string
		wantErr        error
	}{
		{"hit", "tea", nil, true, "tea", nil},
		{"miss", "", nil, false, "", sql.ErrNoRows},
		{"confirm", "", nil, true, "primary", nil},
		{"denied", "", denied, true, "", denied},
		{"syntax", "", syntax, true, "", syntax},
		{"network", "", &net.OpError{Op: "read", Err: io.ErrUnexpectedEOF}, false, "primary", nil},
		{"bad connection", "", driver.ErrBadConn, false, "primary", nil},
		{"invalid connection", "", mysql.ErrInvalidConn, false, "primary", nil},
		{"eof", "", io.EOF, false, "primary", nil},
		{"connect", "", dbcomponent.ErrConnect, false, "primary", nil},
		{"unrelated timeout", "", context.DeadlineExceeded, false, "", context.DeadlineExceeded},
	} {
		t.Run(tc.label, func(t *testing.T) {
			writer := &catalogSource{name: "primary"}
			reader := &catalogSource{name: tc.replica, read: func(context.Context) error { return tc.err }}
			router := catalogRouter(t, writer, reader)
			got, err := catalogName(t.Context(), router.Session(), 42, tc.confirm)
			if got != tc.want || !errors.Is(err, tc.wantErr) || reader.calls == 0 || writer.calls > 1 || (writer.calls == 1) != (tc.want == "primary") {
				t.Fatalf("got %q, %v, reader=%d writer=%d", got, err, reader.calls, writer.calls)
			}
		})
	}
}

func TestCatalogNameBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, total := range []time.Duration{80 * time.Millisecond, time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), total)
			defer cancel()
			writer := &catalogSource{name: "primary"}
			reader := &catalogSource{read: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
			router := catalogRouter(t, writer, reader)
			start := time.Now()
			got, err := catalogName(ctx, router.Session(), 42, false)
			if got != "primary" || err != nil || time.Since(start) != min(total/2, 100*time.Millisecond) {
				t.Fatalf("got %q, %v after %v", got, err, time.Since(start))
			}
			writer.calls = 0
			reader.read = func(context.Context) error { cancel(); return io.EOF }
			if _, err := catalogName(ctx, router.Session(), 42, true); !errors.Is(err, context.Canceled) || writer.calls != 0 {
				t.Fatal("parent cancellation", err, writer.calls)
			}
		}
	})
}

func TestCatalogNameKeepsSessionRouting(t *testing.T) {
	ctx := t.Context()
	writer, reader := &catalogSource{}, &catalogSource{}
	check := func(s *database.Session, source *catalogSource) {
		t.Helper()
		before := source.calls
		if _, err := catalogName(ctx, s, 42, true); !errors.Is(err, sql.ErrNoRows) || source.calls != before+1 {
			t.Fatal("expected one lookup", err, source.calls-before)
		}
	}
	check(catalogRouter(t, writer, nil).Session(), writer)
	router := catalogRouter(t, writer, reader)
	s := router.Session()
	out := s.Within(ctx, func(*data.Scope) error { check(s, writer); return nil })
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	check(s, writer)
	pos, err := router.MySQLPosition(ctx)
	if err != nil {
		t.Fatal(err)
	}
	positioned, err := router.SessionAfterMySQL(ctx, pos)
	if err != nil {
		t.Fatal(err)
	}
	check(positioned, reader)
	if writer.calls != 3 || reader.calls != 1 {
		t.Fatalf("reader=%d writer=%d", reader.calls, writer.calls)
	}
}
