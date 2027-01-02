// Package probe is imported by the client bindings and cannot import the clients.
package probe

import (
	"context"

	"github.com/hyperf/hf/aop"
)

// The tests call the selected methods synchronously and run in sequence.
var (
	Calls        []string
	LastGetValue string
)

func Trace(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	return p.Proceed()
}

type stringValuer interface {
	comparable
	Val() string
}

func RewriteGet[R stringValuer](_ context.Context, p aop.Point) error {
	if aop.Arg[string](p, "key") == "alias" {
		aop.SetArg(p, "key", "key")
	}
	if err := p.Proceed(); err != nil {
		return err
	}
	var zero R
	if cmd, ok := aop.Result[R](p); ok && cmd != zero {
		LastGetValue = cmd.Val()
	}
	return nil
}
