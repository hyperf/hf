// Package mysqlsession scopes the MySQL @tenant variable to one callback on
// a borrowed connection. The application supplies the pool and selects its
// driver. Importing this package does not register a database driver.
package mysqlsession

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// Session exposes only statements that execute on the checked-out connection.
// Do not retain this handle or any open result set after the callback.
type Session interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type session struct{ c *sql.Conn }

func (s session) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return s.c.ExecContext(ctx, q, args...)
}
func (s session) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return s.c.QueryRowContext(ctx, q, args...)
}
func (s session) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.c.QueryContext(ctx, q, args...)
}

// WithTenant assigns @tenant for one callback and clears it before reuse.
// On an error, panic or cancellation the session is discarded conservatively.
// This does not reset other session state and does not provide access control.
// Do not issue transaction control or change other session state from fn.
func WithTenant(ctx context.Context, db *sql.DB, tenant string, fn func(Session) error) (err error) {
	if tenant == "" || fn == nil || db == nil {
		return errors.New("poolguard: require db, tenant and callback")
	}
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	clean := false
	defer func() {
		if !clean {
			// Do not propagate driver.ErrBadConn to a caller as a retry hint.
			// User work may already have made durable changes.
			failure := c.Raw(func(any) error { return driver.ErrBadConn })
			if !errors.Is(failure, driver.ErrBadConn) && !errors.Is(failure, sql.ErrConnDone) {
				err = errors.Join(err, fmt.Errorf("poolguard: discard failed: %w", failure))
			}
			return
		}
		err = errors.Join(err, c.Close())
	}()
	if _, err = c.ExecContext(ctx, "SET @tenant = ?", tenant); err != nil {
		return err
	}
	if err = fn(session{c}); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if _, err = c.ExecContext(cleanup, "SET @tenant = NULL"); err != nil {
		return fmt.Errorf("poolguard: tenant clear failed: %w", err)
	}
	clean = true
	return nil
}
