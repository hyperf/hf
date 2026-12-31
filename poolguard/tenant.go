// Package poolguard provides connection pool diagnostics and preserves
// the original tenant callback API. Both [Probe] and [WithTenant] currently
// target MySQL. Importing this package registers the
// MySQL driver used by [Probe]. Applications that only need a tenant scope
// can import [github.com/hyperf/hf/poolguard/mysqlsession] directly.
package poolguard

import (
	"context"
	"database/sql"

	"github.com/hyperf/hf/poolguard/mysqlsession"
)

// Session exposes statements on the checked-out connection. Do not retain
// this handle or any open result set after the callback.
type Session mysqlsession.Session

// WithTenant assigns MySQL's @tenant for one callback and clears it before reuse.
// On an error, panic or cancellation the session is discarded conservatively.
// This does not reset other session state and does not provide access control.
// Do not issue transaction control or change other session state from fn.
func WithTenant(ctx context.Context, db *sql.DB, tenant string, fn func(Session) error) (err error) {
	// Keep the original named interface for reflection and DI lookups.
	var run func(mysqlsession.Session) error
	if fn != nil {
		run = func(s mysqlsession.Session) error { return fn(s) }
	}
	return mysqlsession.WithTenant(ctx, db, tenant, run)
}
