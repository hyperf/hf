package probe

import (
	"context"

	"github.com/hyperf/hf/aop"
)

type Prefix struct{ Text string }

var _ = aop.OnAnnotation[Prefix](aop.Func(prefixMessage), aop.WithPriority(10))

func prefixMessage(_ context.Context, p aop.Point) error {
	prefix, ok := aop.Annotation[Prefix](p)
	if !ok {
		panic("missing log prefix")
	}
	Calls = append(Calls, "prefix")
	aop.SetArg(p, "msg", prefix.Text+aop.Arg[string](p, "msg"))
	return p.Proceed()
}

func TraceField(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method+"/"+aop.Arg[string](p, "key"))
	return p.Proceed()
}

func RecordFields[F any](_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	fields := aop.Arg[[]F](p, "fields")
	if len(fields) > 1 {
		aop.SetArg(p, "fields", fields[:1])
	}
	return p.Proceed()
}
