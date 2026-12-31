package database_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/go-sql-driver/mysql"
	dbcomponent "github.com/hyperf/hf/components/database"
	"github.com/hyperf/hf/database"
)

// catalogName allows one primary lookup for this repeatable, read-only query.
func catalogName(ctx context.Context, s *database.Session, id uint64, confirmMiss bool) (string, error) {
	lookup := func(ctx context.Context, db database.Executor) (string, error) {
		var name string
		err := db.QueryRowContext(ctx, "SELECT name FROM hf_catalog WHERE id = ?", id).Scan(&name)
		return name, err
	}
	reader := s.Reader()
	// Preserve transaction, sticky and GTID routing, and the single-pool budget.
	if s.BypassCache() || reader == s.Primary() {
		return lookup(ctx, reader)
	}

	budget := 100 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	replica, cancel := context.WithTimeout(ctx, budget)
	name, err := lookup(replica, reader)
	timedOut := replica.Err() == context.DeadlineExceeded && errors.Is(err, context.DeadlineExceeded)
	cancel()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var op *net.OpError
	disconnected := errors.As(err, &op) || errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, mysql.ErrInvalidConn) || errors.Is(err, io.EOF) || errors.Is(err, dbcomponent.ErrConnect)
	if timedOut || disconnected || (confirmMiss && errors.Is(err, sql.ErrNoRows)) {
		return lookup(ctx, s.Primary())
	}
	return name, err
}

func Example() {
	// In an application, inject the component's *database.Router.
	writer := sql.OpenDB(&catalogSource{name: "Tea"})
	defer writer.Close()
	reader := sql.OpenDB(&catalogSource{}) // The replica has not received the row yet.
	defer reader.Close()
	router, err := database.NewRouter(writer, reader)
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	name, err := catalogName(ctx, router.Session(), 42, true)
	fmt.Println(name, err)
	// Output: Tea <nil>
}
