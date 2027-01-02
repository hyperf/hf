//go:build promoted_gormgen

package clients_test

import (
	"example.org/aopclients/genquery"
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
)

// WithContext is promoted from *genquery.Query.
var _ = aop.Weave((*genquery.QueryTx).WithContext, aop.WithAspect(aop.Func(probe.Trace)))
