package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/src/data"
)

type item struct {
	ID    int
	Label string
}

func mapping(table string) Model[item] {
	return Model[item]{
		Table: table, Key: "id", Columns: []string{"label"},
		Values: func(v item) []any { return []any{v.Label} },
		Dest:   func(v *item) []any { return []any{&v.ID, &v.Label} },
	}
}

func TestRepository(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("nil database")
	}
	m := mapping("items")
	r, err := NewRepository(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Columns[0] = "other"
	key := quote("id")
	if !strings.HasSuffix(r.remove, " WHERE "+key+" = ?") || !strings.HasSuffix(r.update, " WHERE "+key+" = ?") || !strings.HasSuffix(r.insert, " VALUES (?, ?)") {
		t.Fatal(r)
	}
	named := "O'Reilly ?"
	for _, insert := range []bool{true, false} {
		got, err := r.args(7, item{Label: named}, insert)
		want := []any{7, named}
		if !insert {
			slices.Reverse(want)
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatal(err, got)
		}
	}
	for _, bad := range []string{"", "id", "ID", "x.y", "a b", strings.Repeat("x", 65), "label,other"} {
		m.Columns[0] = bad
		if _, err := NewRepository(m); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err = r.args(nil, item{}, false); err == nil {
		t.Fatal("missing key")
	}
	r.model.Values = func(item) []any { return nil }
	if err := r.Insert(t.Context(), nil, 7, item{}); err == nil {
		t.Fatal("missing argument")
	}
	r.model.Dest = func(*item) []any { return nil }
	if _, err := r.Find(t.Context(), nil, 7); err == nil {
		t.Fatal("missing destination")
	}
}

func TestQuery(t *testing.T) {
	r, err := NewRepository(mapping("items"))
	if err != nil {
		t.Fatal(err)
	}
	values := []any{3, 2, 1}
	base := Query{}.WhereIn("id", values...)
	values[0] = 999
	named := "O'Reilly ?"
	filtered := base.Where("label", "=", named).Where("id", ">", 0).OrderBy("label", true).Page(5, 2)
	_, args, err := r.listSQL(base)
	if err != nil || !slices.Equal(args, []any{3, 2, 1, 100, 0}) {
		t.Fatal(args, err)
	}
	query, args, err := r.listSQL(filtered)
	want := strings.ReplaceAll("SELECT #id#, #label# FROM #items# WHERE #id# IN (?, ?, ?) AND #label# = ? AND #id# > ? ORDER BY #label# DESC, #id# LIMIT ? OFFSET ?", "#", "\x60")
	if err != nil || query != want || !slices.Equal(args, []any{3, 2, 1, named, 0, 5, 2}) {
		t.Fatal(query, args, err)
	}
	query, args, err = r.listSQL(Query{}.WhereIn("label").Where("id", "!=", nil).Where("label", "=", nil))
	if err != nil || !strings.Contains(query, "1 = 0 AND "+quote("id")+" IS NOT NULL AND "+quote("label")+" IS NULL") || len(args) != 2 {
		t.Fatal(query, args, err)
	}
	for _, bad := range []Query{
		base.Page(0, 0), base.Page(1001, 0), base.Page(1, -1),
		base.Where("other", "=", 1), base.Where("id", "", 1), base.Where("id", ">", nil), base.Where("label", "IS", 1),
		base.OrderBy("", true), base.OrderBy("id DESC", false), base.WhereIn("id,id", 7),
	} {
		if _, err = r.List(t.Context(), nil, bad); err == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
}

func TestHistory(t *testing.T) {
	m := Migration{1, "A", "B"}
	if err := validatePlan("history", []Migration{m}); err != nil {
		t.Fatal(err)
	}
	if err := validatePlan("db.history", nil); err == nil {
		t.Fatal("unsafe history")
	}
	for _, plan := range [][]Migration{{{0, "A", ""}}, {m, m}, {{2, "A", ""}, m}, {{1, " ", ""}}} {
		if err := validatePlan("history", plan); err == nil {
			t.Fatal(plan)
		}
	}
	plan := []Migration{m}
	if err := checkVersion(plan, 0, 1, m.checksum(), "applied"); err != nil {
		t.Fatal(err)
	}
	if err := checkVersion(plan, 0, 1, m.checksum(), "up"); !errors.Is(err, ErrDirty) {
		t.Fatal(err)
	}
	if err := checkVersion(nil, 0, 1, m.checksum(), "applied"); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
	m.Down = "C"
	if err := checkVersion(plan, 0, 1, m.checksum(), "applied"); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
}

func TestLiveMySQL(t *testing.T) {
	if os.Getenv("M8_LIVE") != "1" {
		t.Skip("requires disposable MySQL")
	}
	pool, closeDB, err := data.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	d, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	table := fmt.Sprintf("hf_m8_%d", time.Now().UnixNano())
	history := table + "_history"
	guard := table + "_guard"
	temp := table + "_guarded"
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		if _, err := d.ExecContext(cleanup, "DROP TABLE IF EXISTS "+table+", "+history+", "+guard+", "+temp); err != nil {
			t.Error(err)
		}
	}()
	first := Migration{1, "CREATE TABLE " + table + " (id BIGINT PRIMARY KEY, label VARCHAR(96) NOT NULL) ENGINE=InnoDB", "DROP TABLE " + table}
	second := Migration{2, "ALTER TABLE " + table + " ADD active INT NOT NULL DEFAULT 0", "ALTER TABLE " + table + " DROP COLUMN active"}
	plan := []Migration{first, second}
	migrationCommand := func(name string, args ...string) (string, error) {
		return d.MigrationCommand(ctx, MySQL, history, plan, name, args)
	}
	if _, err := migrationCommand("migrate status"); !errors.Is(err, errHistoryNotFound) {
		t.Fatalf("expected missing history: %v", err)
	}
	var count int
	if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", history).Scan(&count); err != nil || count != 0 {
		t.Fatalf("status created a table: count=%d err=%v", count, err)
	}
	// Two callers must serialize and execute both DDL statements only once.
	both := make(chan error, 2)
	for range 2 {
		go func() { both <- d.Migrate(ctx, history, plan) }()
	}
	if err = errors.Join(<-both, <-both); err != nil {
		t.Fatal(err)
	}
	if err = d.Rollback(ctx, history, plan[:1]); !errors.Is(err, ErrDrift) {
		t.Fatal("truncated plan", err)
	}
	changed := second
	changed.Down = first.Down
	if err = d.Rollback(ctx, history, []Migration{first, changed}); !errors.Is(err, ErrDrift) {
		t.Fatal("modified down", err)
	}
	if err = d.Rollback(ctx, history, plan); err != nil {
		t.Fatal(err)
	}
	if err = d.Migrate(ctx, history, plan); err != nil {
		t.Fatal("reapply", err)
	}
	t.Log("MySQL concurrent migrations serialized, incomplete and altered history rejected, single rollback and reapply passed")

	if _, err := migrationCommand("migrate rollback", "--confirm"); err != nil {
		t.Fatal(err)
	}
	if got, err := migrationCommand("migrate status"); err != nil || got != "1 applied\n2 pending" {
		t.Fatalf("single rollback: %q %v", got, err)
	}
	if _, err := migrationCommand("migrate", "--confirm"); err != nil {
		t.Fatal(err)
	}
	if got, err := migrationCommand("migrate status"); err != nil || got != "1 applied\n2 applied" {
		t.Fatalf("command reapply: %q %v", got, err)
	}
	t.Log("migration commands verified read-only status, single rollback and reapply")

	r, err := NewRepository(mapping(table))
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("abort")
	label := "O'Reilly ?"
	insert := func(scope *data.Scope) error {
		return r.Insert(ctx, scope, 3, item{Label: "abort"})
	}
	out := d.Within(ctx, func(s *data.Scope) error {
		if err := insert(s); err != nil {
			return err
		}
		return sentinel
	})
	if out.State != data.RolledBack || !errors.Is(out.Err, sentinel) {
		t.Fatal(out)
	}
	if _, err = r.Find(ctx, d, 3); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	out = d.Within(ctx, func(s *data.Scope) error {
		for _, id := range []int{2, 1} {
			if err := r.Insert(ctx, s, id, item{Label: label}); err != nil {
				return err
			}
		}
		if err := s.Nested(ctx, func(n *data.Scope) error {
			if e := insert(n); e != nil {
				return e
			}
			return sentinel
		}); !errors.Is(err, sentinel) {
			return fmt.Errorf("nested rollback: %v", err)
		}
		rows, err := r.List(ctx, s, Query{}.WhereIn("id", 1, 2, 3).OrderBy("label", false))
		if err != nil {
			return err
		}
		if !slices.Equal(rows, []item{{1, label}, {2, label}}) {
			return fmt.Errorf("transaction view %v", rows)
		}
		return nil
	})
	if out.State != data.Committed || out.Err != nil {
		t.Fatal(out)
	}
	rows, err := r.List(ctx, d, Query{}.Where("label", "=", label).Page(1, 1))
	if err != nil || !slices.Equal(rows, []item{{2, label}}) {
		t.Fatal(rows, err)
	}
	if err = r.Insert(ctx, d, 1, item{}); err == nil {
		t.Fatal("duplicate id")
	}
	if n, e := r.Update(ctx, d, 1, item{}); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	if got, e := r.Find(ctx, d, 1); got != (item{1, ""}) || e != nil {
		t.Fatal(got, e)
	}
	if n, e := r.Delete(ctx, d, 1); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	if n, e := r.Delete(ctx, d, 1); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	t.Log("MySQL CRUD, duplicate key, zero value, filtered paging, transaction List, root and savepoint rollback passed")

	bad := append(plan, Migration{3, first.Up, ""})
	if err = d.Migrate(ctx, history, bad); !errors.Is(err, ErrDirty) {
		t.Fatal("expected failed DDL", err)
	}
	if err = d.Migrate(ctx, history, plan); !errors.Is(err, ErrDirty) {
		t.Fatal("retry bypassed dirty state", err)
	}
	if err = d.Rollback(ctx, history, bad); !errors.Is(err, ErrDirty) {
		t.Fatal("rollback bypassed dirty state", err)
	}
	t.Log("failed DDL retained dirty marker, migration and rollback both refused")
	// Separate history exercises both a deliberately absent Down and a Down
	// whose DDL fails. The first must leave the applied migration untouched.
	create := "CREATE TABLE " + temp + " (id INT PRIMARY KEY) ENGINE=InnoDB"
	guards := []Migration{{1, create, ""}}
	if err = d.Migrate(ctx, guard, guards); err != nil {
		t.Fatal(err)
	}
	if err = d.Rollback(ctx, guard, guards); !errors.Is(err, ErrIrreversible) {
		t.Fatal("irreversible migration", err)
	}
	guards = append(guards, Migration{2, "ALTER TABLE " + temp + " ADD code INT NULL", create})
	if err = d.Migrate(ctx, guard, guards); err != nil {
		t.Fatal(err)
	}
	if err = d.Rollback(ctx, guard, guards); !errors.Is(err, ErrDirty) {
		t.Fatal("failed down", err)
	}
	if err = d.Migrate(ctx, guard, guards); !errors.Is(err, ErrDirty) {
		t.Fatal("down marker missing", err)
	}
	t.Log("irreversible migration guarded, failed rollback blocked next migration")

}

type valueFunc func() (driver.Value, error)

func (v valueFunc) Value() (driver.Value, error) { return v() }

func TestNullableParameters(t *testing.T) {
	r, err := NewRepository(mapping("items"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var ptr *int64
	nulls := []any{nil, ptr, &ptr, []byte(nil), sql.NullString{}, (*sql.NullInt64)(nil), valueFunc(func() (driver.Value, error) { return []byte(nil), nil })}
	for _, v := range nulls {
		if r.Insert(ctx, nil, v, item{}) == nil {
			t.Fatal("insert accepted NULL")
		}
		if _, e := r.Update(ctx, nil, v, item{}); e == nil {
			t.Fatal("update accepted NULL")
		}
		if _, e := r.Find(ctx, nil, v); e == nil {
			t.Fatal("find accepted NULL")
		}
		if _, e := r.Delete(ctx, nil, v); e == nil {
			t.Fatal("delete accepted NULL")
		}
		q, args, e := r.listSQL(Query{}.Where("label", "=", v).Where("id", "!=", v))
		if e != nil || !strings.Contains(q, " IS NULL AND "+quote("id")+" IS NOT NULL") || len(args) != 2 {
			t.Fatal(q, args, e)
		}
		if _, _, e := r.listSQL(Query{}.Where("label", ">", v)); e == nil {
			t.Fatal("ordered NULL comparison")
		}
	}
	sentinel := errors.New("missing value")
	bad := valueFunc(func() (driver.Value, error) { return nil, sentinel })
	if _, e := r.Delete(ctx, nil, bad); !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
	if _, e := r.List(ctx, nil, Query{}.WhereIn("id", bad)); !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
	invalid := valueFunc(func() (driver.Value, error) { return struct{}{}, nil })
	if _, _, e := r.listSQL(Query{}.Where("id", "=", invalid)); e == nil {
		t.Fatal("invalid driver value")
	}
	var cyclic any
	cyclic = &cyclic
	if _, e := primaryKey(cyclic); e == nil {
		t.Fatal("cyclic value")
	}
	maxID := ^uint64(0)
	calls := 0
	key := valueFunc(func() (driver.Value, error) { calls++; return maxID, nil })
	a, e := r.args(key, item{}, true)
	if e != nil || a[0] != maxID || calls != 1 {
		t.Fatal(a, e, calls)
	}
	_, args, e := r.listSQL(Query{}.Where("id", "=", key).WhereIn("id", &maxID, sql.NullInt64{}))
	if e != nil || calls != 2 || !slices.Equal(args, []any{maxID, maxID, nil, 100, 0}) {
		t.Fatal(args, e, calls)
	}
	if _, e := primaryKey([]byte{}); e != nil {
		t.Fatal("empty non-nil bytes", e)
	}
}
