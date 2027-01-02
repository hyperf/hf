package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hyperf/hf/aop"
	rt "github.com/hyperf/hf/aop/internal/runtime"
)

var target = rt.Meta{Package: "example.org/app", Receiver: "*Reader", Method: "Read", HasContext: true, HasError: true}

func panics(t *testing.T, want string, run func()) {
	t.Helper()
	defer func() {
		if got := recover(); got == nil || !strings.Contains(fmt.Sprint(got), want) {
			t.Errorf("panic = %v, want %q", got, want)
		}
	}()
	run()
}

func TestFrameLifetime(t *testing.T) {
	var p rt.Point
	next := func() error {
		panics(t, "Read", func() { p.Proceed() })
		return nil
	}
	f := rt.Start(&target, nil, next)
	p = f.Point()
	panics(t, "Point", func() { f.Point() })
	if p.Meta() != target || p.Proceed() != nil || p.Proceed() != nil {
		t.Fatal("reentrant attempt damaged the frame")
	}
	f.Close()
	panics(t, "Point", func() { f.Point() })
	for _, invalid := range []rt.Point{p, {}} {
		panics(t, "Proceed", func() { invalid.Proceed() })
		panics(t, "Meta", func() { invalid.Meta() })
		panics(t, "Annotation", func() { rt.Annotation[targetTag](invalid) })
	}
}

func TestContextRetry(t *testing.T) {
	first := t.Context()
	second, cancel := context.WithCancel(first)
	defer cancel()
	third, stop := context.WithCancel(second)
	defer stop()
	ctx := first
	var got context.Context
	f := rt.StartContext(&target, nil, nil, &ctx, func(c context.Context) error {
		got = c
		if c == third {
			panic("downstream")
		}
		return c.Err()
	}, rt.Input("request", &ctx))
	defer f.Close()
	p := f.Point()

	if err := p.Proceed(); err != nil || got != first {
		t.Fatal("lost initial context")
	}
	rt.SetArg[context.Context](p, "request", second)
	panics(t, "downstream", func() { p.ProceedContext(third) })
	if got != third || rt.Arg[context.Context](p, "request") != second {
		t.Fatal("one-shot override leaked into the argument")
	}
	if err := p.ProceedContext(nil); err != nil || got != context.Background() {
		t.Fatal("nil override must use Background")
	}
	cancel()
	if err := p.Proceed(); err != context.Canceled || got != second {
		t.Fatalf("retry did not see changed context: %v", err)
	}
}

type targetTag struct{ Label string }

func TestBindings(t *testing.T) {
	var receiver *strings.Reader
	var arg *int
	var a, b int
	var written [2]bool
	f := rt.StartFull(&target, receiver, written[:], func() error { return nil }, nil, nil,
		rt.Input("n", &arg), rt.Output(0, &a), rt.Output(1, &b), rt.Ann(targetTag{"read"}))
	defer f.Close()
	p := f.Point()
	if rt.Arg[*int](p, "n") != nil || rt.Receiver[*strings.Reader](p) != nil {
		t.Fatal("typed nil lost")
	}
	if tag, ok := rt.Annotation[targetTag](p); !ok || tag.Label != "read" {
		t.Fatal("missing annotation")
	}
	if _, ok := rt.Annotation[struct{}](p); ok {
		t.Fatal("unexpected annotation")
	}
	if v, ok := rt.Result[int](p, nil); ok || v != 0 {
		t.Fatal("unwritten result visible")
	}
	rt.SetResult(p, 0, nil)
	rt.SetResult(p, 42, []int{1})
	if v, ok := rt.Result[int](p, []int{0}); !ok || v != 0 || b != 42 || !written[1] {
		t.Fatal("wrong result binding")
	}
	panics(t, "Arg", func() { rt.Arg[int](p, "n") })
	panics(t, "SetArg", func() { rt.SetArg(p, "unknown", 4) })
	panics(t, "Receiver", func() { rt.Receiver[int](p) })
	panics(t, "Result", func() { rt.Result[string](p, nil) })
	for _, pos := range [][]int{{-1}, {2}, {0, 1}} {
		panics(t, "SetResult", func() { rt.SetResult(p, 0, pos) })
		panics(t, "Result", func() { rt.Result[int](p, pos) })
	}
}

func TestDynamicSettersRejectPoint(t *testing.T) {
	var arg any = "unchanged"
	var out any
	f := rt.Start(&target, make([]bool, 1), func() error { return nil }, rt.Input("payload", &arg), rt.Output(0, &out))
	defer f.Close()
	p := aop.Point(f.Point())
	setArg, setValue, setResult := aop.SetArg[any], aop.SetValue[any], aop.SetResult[any]
	panics(t, "cannot store Point", func() { setArg(p, "payload", p) })
	panics(t, "cannot store Point", func() { setValue(p, p) })
	panics(t, "cannot store Point", func() { setResult(p, 0, p) })
	panics(t, "cannot store Point", func() { setValue(p, &p) })
	if _, written := aop.Result[any](p); written || out != nil || arg != "unchanged" {
		t.Fatal("a rejected write changed a slot")
	}
	setArg(p, "payload", p.Meta())
	setValue(p, aop.Arg[any](p, "payload"))
	if value, written := aop.Result[any](p); !written || value != aop.Meta(target) {
		t.Fatalf("ordinary value = %v, written = %v", value, written)
	}
}

func TestUnhandledError(t *testing.T) {
	cause := errors.New("denied")
	err := aop.UnhandledError{Meta: aop.Meta(target), Err: cause}
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "Read") || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("missing target or cause: %v", err)
	}
}

// Like a generated wrapper, each attempt starts with a shallow copy of the
// outer arguments. Publish its typed results only after the inner layer exits.
func TestNestedAttempts(t *testing.T) {
	type result struct {
		value   *int
		written [1]bool
	}
	var published result
	temporary := errors.New("temporary")
	attempt := 0
	next := func() error {
		published = result{}
		var local result
		n := attempt
		inner := rt.Start(&target, local.written[:], func() error {
			local.value = &n
			local.written[0] = true
			return temporary
		}, rt.Input("n", &n), rt.Output(0, &local.value))
		defer inner.Close()
		point := inner.Point()
		switch rt.Arg[int](point, "n") {
		case 0:
			rt.SetArg(point, "n", 42)
			err := point.Proceed()
			published = local
			return err
		case 1: // Short-circuit without writing.
		case 2:
			rt.SetResult(point, new(int), nil)
			panic(temporary)
		case 3:
			rt.SetResult[*int](point, nil, nil)
		}
		published = local
		return nil
	}
	outer := rt.Start(&target, published.written[:], next, rt.Input("n", &attempt), rt.Output(0, &published.value))
	defer outer.Close()
	p := outer.Point()

	if err := p.Proceed(); err != temporary || rt.Arg[int](p, "n") != 0 {
		t.Fatalf("first attempt: err=%v, outer n=%d", err, attempt)
	}
	if v, ok := rt.Result[*int](p, nil); !ok || v == nil || *v != 42 {
		t.Fatal("lost result returned alongside an error")
	}
	rt.SetArg(p, "n", 1)
	rt.SetResult(p, new(int), nil)
	if err := p.Proceed(); err != nil {
		t.Fatal(err)
	}
	if v, ok := rt.Result[*int](p, nil); ok || v != nil {
		t.Fatal("short circuit inherited an earlier result")
	}
	rt.SetArg(p, "n", 2)
	panics(t, "temporary", func() { p.Proceed() })
	if v, ok := rt.Result[*int](p, nil); ok || v != nil {
		t.Fatal("panic published a partial result")
	}
	rt.SetArg(p, "n", 3)
	if err := p.Proceed(); err != nil {
		t.Fatal(err)
	}
	if v, ok := rt.Result[*int](p, nil); !ok || v != nil {
		t.Fatal("typed nil was not published")
	}
}

func TestDefaultContextArgument(t *testing.T) {
	current := t.Context()
	f := rt.Start(&target, nil, func() error { return current.Err() }, rt.Input("ctx", &current))
	defer f.Close()
	p := f.Point()
	child, cancel := context.WithCancel(current)
	cancel()
	rt.SetArg[context.Context](p, "ctx", child)
	if err := p.Proceed(); err != context.Canceled {
		t.Fatalf("default context: %v", err)
	}
}

func TestFrameCopiesAndReassignment(t *testing.T) {
	next := func() error { return nil }
	f := rt.Start(&target, nil, next)
	other := f
	old := f.Point()
	panics(t, "Point", func() { other.Point() })
	other.Close()
	panics(t, "Meta", func() { old.Meta() })

	f.Close()
	f = rt.Start(&target, nil, next)
	defer f.Close()
	current := f.Point()
	panics(t, "Meta", func() { old.Meta() })
	if current.Meta() != target {
		t.Fatal("fresh frame not usable")
	}
}

func TestInvalidRuntimeBindings(t *testing.T) {
	panics(t, "Input", func() { rt.Input("", new(int)) })
	panics(t, "Input", func() { rt.Input("_", new(int)) })
	panics(t, "Input", func() { rt.Input[int]("n", nil) })
	panics(t, "Output", func() { rt.Output(-1, new(int)) })
	panics(t, "Output", func() { rt.Output[int](0, nil) })
	panics(t, "Start", func() { rt.Start(nil, nil, func() error { return nil }) })
	panics(t, "Start", func() { rt.StartFull(&target, nil, nil, nil, nil, nil) })
	panics(t, "Start", func() {
		rt.StartFull(&target, nil, nil, func() error { return nil }, nil, func(context.Context) error { return nil })
	})
	panics(t, "StartContext", func() { rt.StartContext(&target, nil, nil, nil, nil) })
	f := rt.Start(&target, nil, func() error { return nil })
	defer f.Close()
	p := f.Point()
	panics(t, "ProceedContext", func() { p.ProceedContext(t.Context()) })
}

func TestCloseDuringProceed(t *testing.T) {
	var f rt.Frame
	f = rt.Start(&target, nil, func() error { f.Close(); return nil })
	p := f.Point()
	if err := p.Proceed(); err != nil {
		t.Fatal(err)
	}
	panics(t, "Meta", func() { p.Meta() })
}

func TestContextWithoutBusinessParameter(t *testing.T) {
	meta := rt.Meta{Method: "Health"}
	base := context.Background()
	var got context.Context
	f := rt.StartFull(&meta, nil, nil, nil, base, func(ctx context.Context) error {
		got = ctx
		return nil
	})
	defer f.Close()
	p := f.Point()
	if err := p.ProceedContext(t.Context()); err != nil || got != t.Context() {
		t.Fatal("inner aspect missed the one-shot context")
	}
	if err := p.Proceed(); err != nil || got != context.Background() || p.Meta().HasContext {
		t.Fatal("context override changed the default or target signature")
	}
}

func TestLazyAnnotation(t *testing.T) {
	type used struct{ ID int }
	type unused struct{ Name string }

	var usedCalls, unusedCalls int
	f := rt.Start(&target, nil, func() error { return nil },
		rt.Ann(func() used {
			usedCalls++
			return used{ID: 7}
		}),
		rt.Ann(func() unused {
			unusedCalls++
			return unused{Name: "never"}
		}),
	)
	defer f.Close()
	p := f.Point()

	if usedCalls != 0 || unusedCalls != 0 {
		t.Fatalf("lazy providers evaluated eagerly: used=%d unused=%d", usedCalls, unusedCalls)
	}
	v1, ok := rt.Annotation[used](p)
	if !ok || v1.ID != 7 || usedCalls != 1 {
		t.Fatalf("first read = (%+v, %t) calls=%d", v1, ok, usedCalls)
	}
	v2, ok := rt.Annotation[used](p)
	if !ok || v2.ID != 7 || usedCalls != 1 {
		t.Fatalf("second read re-evaluated provider: (%+v, %t) calls=%d", v2, ok, usedCalls)
	}
	if unusedCalls != 0 {
		t.Fatalf("unread lazy provider called %d times", unusedCalls)
	}

	// Typed nil lazy provider returns (zero, false) without panicking.
	var nilProvider func() used
	f2 := rt.Start(&target, nil, func() error { return nil }, rt.Ann(nilProvider))
	defer f2.Close()
	if v, ok := rt.Annotation[used](f2.Point()); ok || v != (used{}) {
		t.Fatalf("nil provider returned (%+v, %t), want zero/false", v, ok)
	}

	// Concurrent invocations each get independent per-invocation lazy evaluation.
	const workers = 8
	done := make(chan struct{}, workers)
	for i := range workers {
		go func(id int) {
			defer func() { done <- struct{}{} }()
			calls := 0
			fr := rt.Start(&target, nil, func() error { return nil },
				rt.Ann(func() used { calls++; return used{ID: id} }),
			)
			defer fr.Close()
			pt := fr.Point()
			a, ok1 := rt.Annotation[used](pt)
			b, ok2 := rt.Annotation[used](pt)
			if !ok1 || !ok2 || a.ID != id || b.ID != id || calls != 1 {
				t.Errorf("worker %d: a=%+v/%t b=%+v/%t calls=%d", id, a, ok1, b, ok2, calls)
			}
		}(i)
	}
	for range workers {
		<-done
	}

	// Reusing a shared []Slot slice serially and concurrently must never mutate the slice
	// or leak cached lazy annotation values across invocations.
	var seq atomic.Int64
	shared := []rt.Slot{
		rt.Input("x", new(int)),
		rt.Ann(func() used { return used{ID: int(seq.Add(1))} }),
	}
	for want := 1; want <= 2; want++ {
		fr := rt.Start(&target, nil, func() error { return nil }, shared...)
		pt := fr.Point()
		v1, ok1 := rt.Annotation[used](pt)
		v2, ok2 := rt.Annotation[used](pt)
		fr.Close()
		if !ok1 || !ok2 || v1.ID != want || v2.ID != want {
			t.Fatalf("serial shared reuse #%d: got (%+v/%t, %+v/%t), want ID=%d", want, v1, ok1, v2, ok2, want)
		}
	}
	for range workers {
		go func() {
			defer func() { done <- struct{}{} }()
			fr := rt.Start(&target, nil, func() error { return nil }, shared...)
			defer fr.Close()
			pt := fr.Point()
			v1, ok1 := rt.Annotation[used](pt)
			v2, ok2 := rt.Annotation[used](pt)
			if !ok1 || !ok2 || v1.ID != v2.ID || v1.ID <= 2 {
				t.Errorf("concurrent shared reuse: v1=%+v/%t v2=%+v/%t", v1, ok1, v2, ok2)
			}
		}()
	}
	for range workers {
		<-done
	}
}
