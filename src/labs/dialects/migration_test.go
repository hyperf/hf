package dialects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/src/database"
)

func TestMigrationSQLite(t *testing.T) {
	// Independent pooled connections must see the same database and writer lock.
	exerciseMigrations(t, database.SQLite, "sqlite3", filepath.Join(t.TempDir(), "m10.db")+"?_busy_timeout=25", "SELECT sqlite_version()")
}

func TestMigrationPostgreSQL(t *testing.T) {
	if os.Getenv("M9_PG") != "1" {
		t.Skip("requires local PostgreSQL")
	}
	exerciseMigrations(t, database.PostgreSQL, "postgres", "host=127.0.0.1 port=15432 dbname=postgres user=labadmin sslmode=disable connect_timeout=4", "SHOW server_version")
}

func exerciseMigrations(t *testing.T, dialect database.Dialect, driver, dsn, versionQuery string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := sql.Open(driver, dsn)
	check(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(2)
	db, err := database.New(pool)
	check(t, err)
	var version string
	check(t, db.QueryRowContext(ctx, versionQuery).Scan(&version))
	t.Logf("engine=%s version=%s", dialect, version)

	suffix := fmt.Sprint(time.Now().UnixNano())
	history, items, index := "hf_history"+suffix, "hf_items"+suffix, "hf_idx"+suffix
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		for _, table := range []string{items, history} {
			if _, err := db.ExecContext(clean, "DROP TABLE IF EXISTS "+table); err != nil {
				t.Error(err)
			}
		}
	}()
	plan := []database.Migration{
		{Version: 1, Up: "CREATE TABLE " + items + " (id BIGINT PRIMARY KEY)", Down: "DROP TABLE " + items},
		{Version: 4, Up: "ALTER TABLE " + items + " ADD COLUMN label TEXT;", Down: "ALTER TABLE " + items + " DROP COLUMN label"},
		{Version: 7, Up: "CREATE UNIQUE INDEX " + index + " ON " + items + " (label)", Down: "DROP INDEX " + index},
	}
	up := func(p []database.Migration) error { return db.MigrateFor(ctx, dialect, history, p) }
	down := func() error { return db.RollbackFor(ctx, dialect, history, plan) }
	exec := func(stmt string) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		check(t, err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		check(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+history).Scan(&n))
		if n != want {
			t.Fatalf("expected %d history entries, got %d", want, n)
		}
	}
	// Query status with writes disabled by the engine, even before the
	// application has created its history table.
	readDSN := dsn + " default_transaction_read_only=on"
	if dialect == database.SQLite {
		readDSN = dsn + "&_query_only=on"
	}
	readPool, err := sql.Open(driver, readDSN)
	check(t, err)
	defer readPool.Close()
	reader, err := database.New(readPool)
	check(t, err)
	status := func() (string, error) {
		return reader.MigrationCommand(ctx, dialect, history, plan, "migrate status", nil)
	}
	assertStatus := func(want string) {
		t.Helper()
		got, err := status()
		check(t, err)
		if got != want {
			t.Fatalf("migrate status = %q, want %q", got, want)
		}
	}
	if got, err := status(); got != "" || err == nil || !strings.Contains(err.Error(), "history table not found") {
		t.Fatalf("migrate status on missing history: %q %v", got, err)
	}
	// Failed bootstrap must roll back history creation and the first DDL.
	invalid := slices.Clone(plan)
	invalid[1].Up = plan[0].Up
	if err := up(invalid); err == nil || !strings.Contains(err.Error(), "migration 4 up") {
		t.Fatal("expected failed bootstrap", err)
	}
	for _, table := range []string{history, items} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err == nil {
			t.Fatalf("%s survived failed bootstrap", table)
		}
	}
	check(t, up(plan[:1]))
	exec("INSERT INTO " + items + " (id) VALUES (1)")
	// An error halfway through the suffix must preserve the old prefix and data.
	invalid = slices.Clone(plan)
	invalid[2].Up = plan[0].Up
	if err := up(invalid); err == nil || !strings.Contains(err.Error(), "migration 7 up") {
		t.Fatal("expected failed suffix", err)
	}
	count(1)
	check(t, up(plan))
	check(t, up(plan))
	count(3)
	exec("UPDATE " + items + " SET label='深圳' WHERE id=1")
	t.Log("bootstrap and suffix failures rolled back DDL and history; ordered retry and repeated apply passed")

	assertStatus("1 applied\n4 applied\n7 applied")
	for _, command := range []string{"migrate", "migrate rollback"} {
		if _, err := db.MigrationCommand(ctx, dialect, history, plan, command, nil); err == nil {
			t.Fatalf("%s did not require confirmation", command)
		}
	}
	count(3)
	_, err = db.MigrationCommand(ctx, dialect, history, plan, "migrate rollback", []string{"--confirm"})
	check(t, err)
	count(2)
	assertStatus("1 applied\n4 applied\n7 pending")
	_, err = db.MigrationCommand(ctx, dialect, history, plan, "migrate", []string{"--confirm"})
	check(t, err)
	count(3)
	assertStatus("1 applied\n4 applied\n7 applied")
	t.Log("read-only migrate status, confirmed single rollback and reapply passed")

	migrationContention(t, ctx, db, dialect, history, plan)
	// A competing transaction has finished. The same plan can now proceed.
	check(t, up(plan))
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := db.RollbackFor(canceled, dialect, history, plan); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	changed := slices.Clone(plan)
	changed[0].Down += " "
	for _, test := range []error{up(plan[:2]), up(changed), db.RollbackFor(ctx, dialect, history, changed)} {
		if !errors.Is(test, database.ErrDrift) {
			t.Fatal("expected history drift", test)
		}
	}
	exec("UPDATE " + history + " SET state='up' WHERE version=1")
	if got, err := status(); got != "" || !errors.Is(err, database.ErrDirty) {
		t.Fatalf("migrate status on dirty history: %q %v", got, err)
	}
	if err := down(); !errors.Is(err, database.ErrDirty) {
		t.Fatal("dirty history", err)
	}
	exec("UPDATE " + history + " SET state='applied' WHERE version=1")
	count(3)
	t.Log("writer contention, cancellation, version drift, checksum drift and dirty history blocked")

	// Remove the index externally to force a database error during Down.
	exec(plan[2].Down)
	if err := down(); err == nil || !strings.Contains(err.Error(), "migration 7 down") {
		t.Fatal("missing index", err)
	}
	count(3)
	exec(plan[2].Up)
	check(t, down())
	count(2)
	var label string
	check(t, db.QueryRowContext(ctx, "SELECT label FROM "+items+" WHERE id=1").Scan(&label))
	if label != "深圳" {
		t.Fatal("existing row changed", label)
	}
	check(t, down())
	count(1)
	check(t, down())
	check(t, down())
	count(0)
	irreversible := slices.Clone(plan[:1])
	irreversible[0].Down = ""
	check(t, up(irreversible))
	if err := db.RollbackFor(ctx, dialect, history, irreversible); !errors.Is(err, database.ErrIrreversible) {
		t.Fatal("irreversible", err)
	}
	count(1)
	exec("INSERT INTO " + items + " (id) VALUES (2)")
	t.Log("failed down retained history; single-step rollback, preserved Unicode row, empty and irreversible guards passed")
}

func migrationContention(t *testing.T, ctx context.Context, db *database.Database, dialect database.Dialect, history string, plan []database.Migration) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	if dialect == database.PostgreSQL {
		_, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", `hf:migration:"`+history+`"`)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE "+history+" SET state=state WHERE version=1")
	}
	check(t, err)
	if err := db.MigrateFor(ctx, dialect, history, plan); !errors.Is(err, database.ErrMigrationBusy) {
		t.Fatal("concurrent no-op apply should be blocked", err)
	}
	if err := db.RollbackFor(ctx, dialect, history, plan); !errors.Is(err, database.ErrMigrationBusy) {
		t.Fatal("concurrent rollback should be blocked", err)
	}
}
