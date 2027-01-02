//go:build promoted_sqlx

package clients_test

import (
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/jmoiron/sqlx"
)

// ExecContext is promoted from standard library *sql.DB.
var _ = aop.Weave((*sqlx.DB).ExecContext, aop.WithAspect(aop.Func(probe.Trace)))
