package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

type historyProbe struct {
	visible  bool
	queryErr error
	rows     [][]driver.Value
	queries  []string
	writes   int
}

func (p *historyProbe) Driver() driver.Driver                        { return nil }
func (p *historyProbe) Connect(context.Context) (driver.Conn, error) { return p, nil }
func (*historyProbe) Close() error                                   { return nil }
func (*historyProbe) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (*historyProbe) Begin() (driver.Tx, error) { return nil, errors.New("unexpected transaction") }
func (p *historyProbe) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	p.writes++
	return nil, errors.New("unexpected write")
}
func (p *historyProbe) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	p.queries = append(p.queries, query)
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	if !strings.HasPrefix(query, "SELECT ") {
		return nil, errors.New("unexpected statement")
	}
	if len(args) == 1 {
		return &historyRows{[]string{"visible"}, [][]driver.Value{{p.visible}}}, nil
	}
	return &historyRows{[]string{"version", "digest", "state"}, p.rows}, nil
}

type historyRows struct {
	cols []string
	rows [][]driver.Value
}

func (r *historyRows) Columns() []string { return r.cols }
func (*historyRows) Close() error        { return nil }
func (r *historyRows) Next(v []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(v, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func TestMigrationCommand(t *testing.T) {
	probe := &historyProbe{}
	pool := sql.OpenDB(probe)
	defer pool.Close()
	db, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	plan := []Migration{
		{1, "CREATE TABLE items (id BIGINT PRIMARY KEY)", ""},
		{7, "CREATE INDEX items_idx ON items (id)", "DROP INDEX items_idx"},
	}
	const status = "migrate status"
	ctx := t.Context()
	invoke := func(d Dialect, name string, args ...string) (string, error) {
		return db.MigrationCommand(ctx, d, "schema_history", plan, name, args)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"migrate", nil}, {"migrate", []string{"--force"}}, {"migrate rollback", nil},
		{"migrate rollback", []string{"--confirm", "--confirm"}}, {status, []string{"--confirm"}},
		{"migrate reset", []string{"--confirm"}}, {"migrate:status", nil}, {"migrate:rollback", []string{"--confirm"}},
	} {
		if text, err := invoke(MySQL, tc.name, tc.args...); err == nil || text != "" {
			t.Fatalf("accepted %v", tc)
		}
	}
	for _, d := range []Dialect{MySQL, PostgreSQL, SQLite, SQLServer} {
		if _, err := db.MigrationCommand(ctx, d, "invalid.name", plan, status, nil); err == nil {
			t.Fatalf("%s accepted invalid history", d)
		}
		if _, err := db.MigrationCommand(ctx, d, "schema_history", nil, status, nil); err == nil {
			t.Fatalf("%s accepted empty plan", d)
		}
	}
	if _, err := invoke(SQLServer, status); err == nil {
		t.Fatal("accepted unsupported dialect")
	}
	if len(probe.queries) != 0 || probe.writes != 0 {
		t.Fatal("invalid input reached database")
	}

	for _, d := range []Dialect{MySQL, PostgreSQL, SQLite} {
		probe.visible = false
		probe.queries = nil
		if text, err := invoke(d, status); !errors.Is(err, errHistoryNotFound) || text != "" || len(probe.queries) != 1 {
			t.Fatalf("%s missing: %q %v %v", d, text, err, probe.queries)
		}
		probe.visible = true
		probe.rows = nil
		if text, err := invoke(d, status); err != nil || text != "1 pending\n7 pending" {
			t.Fatalf("%s pending: %q %v", d, text, err)
		}
		probe.rows = [][]driver.Value{{int64(1), plan[0].checksum(), "applied"}}
		if text, err := invoke(d, status); err != nil || text != "1 applied\n7 pending" {
			t.Fatalf("%s applied: %q %v", d, text, err)
		}
		if !strings.Contains(probe.queries[len(probe.queries)-1], "FROM "+d.quote("schema_history")+" ORDER BY version") {
			t.Fatalf("%s query: %v", d, probe.queries)
		}
		probe.rows[0][2] = "private-state"
		if text, err := invoke(d, status); err != ErrDirty || text != "" {
			t.Fatalf("%s dirty: %q %v", d, text, err)
		}
		probe.rows[0][2] = "applied"
		probe.rows[0][1] = plan[1].checksum()
		if text, err := invoke(d, status); err != ErrDrift || text != "" {
			t.Fatalf("%s drift: %q %v", d, text, err)
		}
	}
	probe.queryErr = errors.New("private DSN")
	for _, name := range []string{status, "migrate", "migrate rollback"} {
		args := []string{"--confirm"}
		if name == status {
			args = nil
		}
		if text, err := invoke(MySQL, name, args...); err == nil || text != "" || errors.Is(err, errHistoryNotFound) || strings.Contains(err.Error(), "private") {
			t.Fatalf("%s unknown: %q %v", name, text, err)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := db.MigrationCommand(stopped, SQLite, "history", plan, status, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if probe.writes != 0 || pool.Stats().InUse != 0 {
		t.Fatalf("writes=%d inUse=%d", probe.writes, pool.Stats().InUse)
	}
}
