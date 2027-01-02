package aop_test

import (
	"context"
	"testing"

	"github.com/hyperf/hf/aop"
	"github.com/hyperf/hf/aop/internal/runtime"
)

type policy struct{ limit int }

type guard struct {
	aop.RequireContext
	aop.RequireError
}

func (guard) Process(_ context.Context, p aop.Point) error { return p.Proceed() }

func forward(ctx context.Context, p aop.Point) error { return p.ProceedContext(ctx) }

func read(ctx context.Context) error { return ctx.Err() }

func readAll(ctx context.Context) error { return read(ctx) }

var _ = aop.OnAnnotation[policy](guard{}, aop.WithPriority(10))
var _ = aop.Weave(aop.Match("read*").Exclude("readAll"), aop.WithAnnotation(policy{limit: 2}))

func TestRequireWithoutWeaving(t *testing.T) {
	// Call the guard directly so a native go test can recover the panic.
	defer func() {
		const want = "aop: required weaving was not applied; use hf go, hf test or hf build"
		if got := recover(); got != want {
			t.Fatalf("Require panic = %v, want %q", got, want)
		}
	}()
	aop.Require(aop.Weave(readAll,
		aop.WithAspect(aop.Func(forward)),
		aop.WithRequireContext(),
		aop.WithRequireError(),
	))
}

func TestFuncProcess(t *testing.T) {
	ctx := t.Context()
	meta := aop.Meta{Method: "read", HasContext: true, HasError: true}
	frame := runtime.StartFull((*runtime.Meta)(&meta), nil, nil, nil, context.Background(), func(got context.Context) error {
		if got != ctx {
			t.Fatal("Func.Process lost the supplied context")
		}
		return context.Canceled
	})
	defer frame.Close()
	p := aop.Point(frame.Point())

	var aspect aop.Aspect = aop.Func(forward)
	if err := aspect.Process(ctx, p); err != context.Canceled {
		t.Fatalf("Process returned %v, want context.Canceled", err)
	}
}

func TestPointAccessors(t *testing.T) {
	type store struct{ id int }
	recv := &store{id: 1}
	meta := aop.Meta{Receiver: "*store", Method: "lookup"}
	key := "old"
	var values [2]int
	var written [2]bool
	frame := runtime.StartFull((*runtime.Meta)(&meta), recv, written[:], func() error { return nil }, nil, nil,
		runtime.Input("key", &key), runtime.Ann(policy{limit: 5}),
		runtime.Output(0, &values[0]), runtime.Output(1, &values[1]),
	)
	defer frame.Close()
	p := aop.Point(frame.Point())

	if aop.Receiver[*store](p) != recv || p.Meta() != meta {
		t.Fatal("lost receiver or metadata")
	}
	if v, ok := aop.Annotation[policy](p); !ok || v.limit != 5 {
		t.Fatalf("Annotation = %+v, %v", v, ok)
	}
	aop.SetArg(p, "key", "new")
	if got := aop.Arg[string](p, "key"); got != "new" || key != "new" {
		t.Fatalf("Arg = %q, key = %q", got, key)
	}

	aop.SetValue(p, 7)
	aop.SetResult(p, 1, 0)
	if got, ok := aop.Result[int](p); !ok || got != 7 {
		t.Fatalf("default result = %d, %v", got, ok)
	}
	if got, ok := aop.Result[int](p, 0); !ok || got != 7 {
		t.Fatalf("result[0] = %d, %v", got, ok)
	}
	if got, ok := aop.Result[int](p, 1); !ok || got != 0 || values != [2]int{7, 0} {
		t.Fatalf("result[1] = %d, %v, values = %v", got, ok, values)
	}
}
