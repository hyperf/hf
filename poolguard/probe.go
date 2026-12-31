package poolguard

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Report contains observed relations instead of run-specific connection IDs.
// A successful control proves that unguarded reuse retains @tenant.
type Report struct {
	Version string         `json:"server"`
	MaxOpen int            `json:"max_open_per_pool"`
	Cases   map[string]any `json:"cases"`
	Passed  int            `json:"passed"`
	OK      bool           `json:"ok"`
}
type facts map[string]any
type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func check(ok bool, msg string) error {
	if !ok {
		return errors.New(msg)
	}
	return nil
}

func labDSN(dsn string) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || cfg.User != "m3" || cfg.DBName != "m3test" ||
		(cfg.Addr != "127.0.0.1:13306" && cfg.Addr != "127.0.0.1:14000") {
		return nil, errors.New("set M3_DSN for the local m3test fixture only (m3, TCP 127.0.0.1:13306 or :14000)")
	}
	cfg.Timeout = 3 * time.Second
	cfg.CheckConnLiveness = true
	return cfg, nil
}

func single(cfg *mysql.Config) (*sql.DB, error) {
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// Probe exercises the local m3test fixture, including session reuse,
// cancellation and connection loss. It requires a deadline and creates
// a uniquely named table for the transactional cancellation check.
func Probe(ctx context.Context, dsn string) (r Report, err error) {
	if _, ok := ctx.Deadline(); !ok {
		return r, errors.New("pool probe requires a deadline")
	}
	cfg, err := labDSN(dsn)
	if err != nil {
		return r, err
	}
	db, err := single(cfg)
	if err != nil {
		return r, err
	}
	defer func() { err = errors.Join(err, db.Close()); r.OK = err == nil }()
	if err = db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&r.Version); err != nil {
		return r, err
	}
	r.MaxOpen = db.Stats().MaxOpenConnections
	r.Cases = make(map[string]any)
	suite := []struct {
		name string
		fn   func(context.Context, *sql.DB) (facts, error)
	}{
		{"wait_cancel", waitCancel},
		{"rows_early_close", rowsClose},
		{"unguarded_control", control},
		{"scoped_tenant", scoped},
		{"discard_on_failure", adverse},
		{"transaction_cancel", cancelTx},
		{"statement_cancel", func(c context.Context, p *sql.DB) (facts, error) { return cancelQuery(c, p, cfg) }},
		{"dead_idle_tcp", func(c context.Context, _ *sql.DB) (facts, error) { return deadIdle(c, cfg) }},
	}
	for _, test := range suite {
		fact, e := test.fn(ctx, db)
		r.Cases[test.name] = fact
		if e != nil {
			return r, fmt.Errorf("%s: %w", test.name, e)
		}
		if db.Stats().InUse != 0 {
			return r, fmt.Errorf("%s leaked a checkout", test.name)
		}
		r.Passed++
	}
	return r, nil
}

func readID(ctx context.Context, q queryer) (uint64, error) {
	var id uint64
	err := q.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&id)
	return id, err
}

func readScope(ctx context.Context, q queryer) (uint64, sql.NullString, error) {
	var id uint64
	var v sql.NullString
	err := q.QueryRowContext(ctx, "SELECT CONNECTION_ID(),@tenant").Scan(&id, &v)
	return id, v, err
}

func waitCancel(ctx context.Context, db *sql.DB) (facts, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	id, err := readID(ctx, conn)
	if err != nil {
		return nil, err
	}
	before := db.Stats().WaitCount
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		acquired, e := db.Conn(child)
		if e == nil {
			acquired.Close()
			e = errors.New("queue bypassed")
		}
		done <- e
	}()
	for db.Stats().WaitCount == before {
		select {
		case e := <-done:
			return nil, e
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	e := <-done
	after, err := readID(ctx, conn)
	if err != nil {
		return nil, err
	}
	waited := db.Stats().WaitCount - before
	same := id == after && db.Stats().InUse == 1
	return facts{"queued": waited, "canceled": errors.Is(e, context.Canceled), "holder_survived": same}, check(waited == 1 && same && errors.Is(e, context.Canceled), "failed to isolate waiting cancellation")
}

func rowsClose(ctx context.Context, db *sql.DB) (facts, error) {
	// Avoid relying on unspecified UNION ordering for the first row.
	rows, err := db.QueryContext(ctx, "SELECT NULL AS n UNION ALL SELECT NULL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, errors.Join(rows.Err(), errors.New("missing first row"))
	}
	var n sql.NullString
	if err = rows.Scan(&n); err != nil {
		return nil, err
	}
	held := db.Stats().InUse
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	released := db.Stats().InUse
	if err = db.PingContext(ctx); err != nil {
		return nil, err
	}
	return facts{"null": !n.Valid, "in_use_before_close": held, "in_use_after_close": released}, check(!n.Valid && held == 1 && released == 0, "rows checkout leak")
}

func control(ctx context.Context, db *sql.DB) (facts, error) {
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	id, err := readID(ctx, c)
	if err != nil {
		return nil, err
	}
	if _, err = c.ExecContext(ctx, "SET @tenant='alice'"); err != nil {
		return nil, err
	}
	if err = c.Close(); err != nil {
		return nil, err
	}
	after, v, err := readScope(ctx, db)
	if err != nil {
		return nil, err
	}
	return facts{"same_connection": id == after, "next_borrower_saw": v.String}, check(id == after && v.Valid && v.String == "alice", "unexpected driver behavior: update control expectation")
}

func scoped(ctx context.Context, db *sql.DB) (facts, error) {
	var inside uint64
	var value sql.NullString
	err := WithTenant(ctx, db, "bob", func(c Session) error {
		var e error
		inside, value, e = readScope(ctx, c)
		return e
	})
	if err != nil {
		return nil, err
	}
	after, v, err := readScope(ctx, db)
	if err != nil {
		return nil, err
	}
	return facts{"same_connection": inside == after, "inside": value.String, "next_borrower_null": !v.Valid}, check(inside == after && value.String == "bob" && !v.Valid, "scoped tenant not isolated")
}

func adverse(ctx context.Context, db *sql.DB) (facts, error) {
	f := facts{}
	for _, scenario := range []string{"error", "panic", "context_cancel"} {
		child, cancel := context.WithCancel(ctx)
		before, err := readID(ctx, db)
		if err != nil {
			cancel()
			return nil, err
		}
		sentinel := errors.New("deliberate callback failure")
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			err = WithTenant(child, db, "charlie", func(c Session) error {
				id, t, e := readScope(child, c)
				if e != nil {
					return e
				}
				if id != before || t.String != "charlie" {
					return errors.New("unexpected callback session")
				}
				switch scenario {
				case "panic":
					panic(sentinel)
				case "error":
					return sentinel
				default:
					cancel()
					return nil
				}
			})
		}()
		cancel()
		preserved := (scenario == "error" && errors.Is(err, sentinel)) || (scenario == "panic" && recovered == sentinel) || (scenario == "context_cancel" && errors.Is(err, context.Canceled))
		if !preserved {
			return f, fmt.Errorf("%s not propagated", scenario)
		}
		after, v, e := readScope(ctx, db)
		if e != nil {
			return f, e
		}
		f[scenario] = facts{"preserved": preserved, "replaced": before != after, "next_borrower_null": !v.Valid}
		if before == after || v.Valid {
			return f, fmt.Errorf("%s failed to discard suspect connection", scenario)
		}
	}
	return f, nil
}

func cancelTx(ctx context.Context, db *sql.DB) (f facts, err error) {
	var suffix [8]byte
	if _, err = rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	table := fmt.Sprintf("m3_pool_%x", suffix)
	if _, err = db.ExecContext(ctx, "CREATE TABLE "+table+" (id BIGINT PRIMARY KEY) ENGINE=InnoDB"); err != nil {
		return nil, err
	}
	defer func() {
		cleanup, end := context.WithTimeout(context.Background(), 8*time.Second)
		defer end()
		_, e := db.ExecContext(cleanup, "DROP TABLE "+table)
		err = errors.Join(err, e)
	}()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	tx, err := db.BeginTx(child, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(child, "INSERT INTO "+table+" VALUES(1)"); err != nil {
		return nil, err
	}
	var inside, after int
	if err = tx.QueryRowContext(child, "SELECT COUNT(*) FROM "+table).Scan(&inside); err != nil {
		return nil, err
	}
	cancel()
	commit := tx.Commit()
	blocked := errors.Is(commit, context.Canceled) || errors.Is(commit, sql.ErrTxDone)
	// MaxOpenConns=1: this query also waits for the rollback to release its lease.
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&after); err != nil {
		return nil, err
	}
	return facts{"inside": inside, "commit_refused": blocked, "after": after}, check(blocked && inside == 1 && after == 0, "transaction cancellation allowed a durable row")
}

func cancelQuery(ctx context.Context, db *sql.DB, cfg *mysql.Config) (facts, error) {
	observer, err := single(cfg)
	if err != nil {
		return nil, err
	}
	defer observer.Close()
	if err = observer.PingContext(ctx); err != nil {
		return nil, err
	}
	id, err := readID(ctx, db)
	if err != nil {
		return nil, err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var n int
		done <- db.QueryRowContext(child, "SELECT SLEEP(3)").Scan(&n)
	}()
	// Observe just our own query before canceling. A pre-canceled request
	// would not prove that an in-flight MySQL command is interrupted.
	for {
		var info sql.NullString
		err = observer.QueryRowContext(ctx, "SELECT INFO FROM information_schema.processlist WHERE ID = ?", id).Scan(&info)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if info.Valid && strings.Contains(strings.ToUpper(info.String), "SLEEP") {
			break
		}
		select {
		case e := <-done:
			return nil, fmt.Errorf("slow statement completed before observation (%v)", e)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	queryErr := <-done
	next, err := readID(ctx, db)
	if err != nil {
		return nil, err
	}
	canceled := errors.Is(queryErr, context.Canceled)
	return facts{"running_observed": true, "client_canceled": canceled, "replaced": id != next}, check(canceled && id != next, "client did not cancel and replace slow connection")
}

func deadIdle(ctx context.Context, cfg *mysql.Config) (facts, error) {
	isolated := cfg.Clone()
	var dials atomic.Int32
	first := make(chan net.Conn, 1)
	isolated.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e == nil && dials.Add(1) == 1 {
			first <- c
		}
		return c, e
	}
	db, err := single(isolated)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	id, err := readID(ctx, db)
	if err != nil {
		return nil, err
	}
	if db.Stats().Idle != 1 {
		return nil, errors.New("expected one idle TCP session")
	}
	// Break only the client-side TCP socket owned by this isolated probe.
	if err = (<-first).Close(); err != nil {
		return nil, err
	}
	next, err := readID(ctx, db)
	if err != nil {
		return nil, err
	}
	return facts{"replaced": id != next, "dials": dials.Load()}, check(id != next && dials.Load() == 2, "failed to replace one stale socket")
}
