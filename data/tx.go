// Package data preserves the order interoperability example and its original
// transaction API. In the full module, importing data registers the MySQL
// driver and includes the local MySQL and Redis fixtures. The bundled runtime
// includes only the transaction aliases and [Within].
//
// New applications can use [github.com/hyperf/hf/data/transaction] for
// transaction scopes and [github.com/hyperf/hf/database] for SQL queries.
// Both accept a pool supplied by the application.
package data

import (
	"context"
	"database/sql"

	"github.com/hyperf/hf/data/transaction"
)

type (
	State   = transaction.State
	Outcome = transaction.Outcome
	Hook    = transaction.Hook
	Scope   = transaction.Scope
)

const (
	NotStarted = transaction.NotStarted
	RolledBack = transaction.RolledBack
	Committed  = transaction.Committed
	Unknown    = transaction.Unknown
)

// Within preserves existing callbacks, including database and ORM scopes.
func Within(c context.Context, db *sql.DB, fn func(*Scope) error) Outcome {
	return transaction.Within(c, db, fn)
}
