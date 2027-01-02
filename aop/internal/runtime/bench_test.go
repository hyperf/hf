package runtime_test

import (
	"context"
	"testing"

	"github.com/hyperf/hf/aop"
	rt "github.com/hyperf/hf/aop/internal/runtime"
)

// Measure the generated-code primitives across package boundaries. These
// are not compiler integration benchmarks.
func BenchmarkFrame(b *testing.B) {
	for _, tc := range []struct {
		name string
		run  func(int) int
	}{
		{"Proceed", simple},
		{"Retry", retry},
		{"Results", results},
		{"Context", withContext},
		{"Annotation", annotation},
		{"InterfaceReceiver", withReceiver},
		{"PointerReceiver", withPointerReceiver},
		{"ValueReceiver", withValueReceiver},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if tc.run(41) != 42 {
					b.Fatal("invalid result")
				}
			}
		})
	}
}

func simple(n int) int {
	f := rt.Start(&target, nil, func() error { n++; return nil })
	defer f.Close()
	p := aop.Point(f.Point())
	_ = p.Proceed()
	return n
}

func retry(n int) int {
	var out int
	f := rt.Start(&target, nil, func() error { out = n; return nil }, rt.Input("n", &n))
	defer f.Close()
	p := aop.Point(f.Point())
	_ = p.Proceed()
	aop.SetArg(p, "n", aop.Arg[int](p, "n")+1)
	_ = p.Proceed()
	return out
}

func results(n int) int {
	var out [2]int
	var written [2]bool
	f := rt.Start(&target, written[:], func() error { return nil }, rt.Output(0, &out[0]), rt.Output(1, &out[1]))
	defer f.Close()
	p := aop.Point(f.Point())
	aop.SetValue(p, n)
	v, _ := aop.Result[int](p)
	aop.SetResult(p, 1, v+1)
	v, _ = aop.Result[int](p, 1)
	return v
}

func withContext(n int) int {
	ctx := context.Background()
	f := rt.StartContext(&target, nil, nil, &ctx, func(c context.Context) error { n++; return c.Err() }, rt.Input("ctx", &ctx))
	defer f.Close()
	p := aop.Point(f.Point())
	aop.SetArg[context.Context](p, "ctx", context.Background())
	_ = p.Proceed()
	return n
}

type rule struct {
	Label string
	Max   int
}

func annotation(n int) int {
	f := rt.Start(&target, nil, func() error { return nil }, rt.Ann(rule{Label: "audit", Max: n}))
	defer f.Close()
	p := aop.Point(f.Point())
	r, _ := aop.Annotation[rule](p)
	return r.Max + 1
}

type reader struct{ limit int }

func (r *reader) Limit() int { return r.limit }

var service = &reader{limit: 1}

func withReceiver(n int) int {
	f := rt.StartFull(&target, service, nil, func() error { n++; return nil }, nil, nil)
	defer f.Close()
	p := aop.Point(f.Point())
	if aop.Receiver[interface{ Limit() int }](p).Limit() > 0 {
		_ = p.Proceed()
	}
	return n
}

func withPointerReceiver(n int) int {
	f := rt.StartFull(&target, service, nil, func() error { n++; return nil }, nil, nil)
	defer f.Close()
	p := aop.Point(f.Point())
	if aop.Receiver[*reader](p).limit > 0 {
		_ = p.Proceed()
	}
	return n
}

type valueReceiver struct {
	name  string
	limit int
}

func (r valueReceiver) Limit() int { return r.limit }

func withValueReceiver(n int) int {
	r := valueReceiver{name: "reader", limit: n}
	f := rt.StartFull(&target, r, nil, func() error { n++; return nil }, nil, nil)
	defer f.Close()
	p := aop.Point(f.Point())
	if aop.Receiver[valueReceiver](p).limit > 0 {
		_ = p.Proceed()
	}
	return n
}

//go:noinline
func callValueInterface(c interface{ Limit() int }) int { return c.Limit() }

var receiverLimit = 41

func withValueInterfaceReceiver(n int) int {
	r := valueReceiver{name: "reader", limit: n}
	f := rt.StartFull(&target, r, nil, func() error { n++; return nil }, nil, nil)
	defer f.Close()
	p := aop.Point(f.Point())
	if aop.Receiver[interface{ Limit() int }](p).Limit() > 0 {
		_ = p.Proceed()
	}
	return n
}

// Compare the runtime StartFull + Receiver primitive on a multi-word value
// receiver against a native non-inlined Go interface conversion so Go's own
// boxing cost is isolated from AOP overhead.
func BenchmarkReceiverBoxing(b *testing.B) {
	b.Run("Direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r := valueReceiver{name: "reader", limit: receiverLimit}
			if callValueInterface(r)+1 != 42 {
				b.Fatal("invalid result")
			}
		}
	})
	b.Run("Woven", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if withValueInterfaceReceiver(receiverLimit) != 42 {
				b.Fatal("invalid result")
			}
		}
	})
}

// Compare the public optional index with a fixed-arity adapter over the
// same runtime slots. The adapter is a benchmark control, not a second API.
func fixedResult(p aop.Point, index int) (int, bool) {
	return rt.Result[int](rt.Point(p), []int{index})
}

func fixedSetResult(p aop.Point, value, index int) {
	rt.SetResult(rt.Point(p), value, []int{index})
}

func BenchmarkIndex(b *testing.B) {
	var n int
	var written [1]bool
	f := rt.Start(&target, written[:], func() error { return nil }, rt.Output(0, &n))
	defer f.Close()
	p := aop.Point(f.Point())
	b.Run("Fixed", func(b *testing.B) {
		n, written[0] = 0, false
		for b.Loop() {
			fixedSetResult(p, 42, 0)
			if v, ok := fixedResult(p, 0); !ok || v != 42 {
				b.Fatal(v, ok)
			}
		}
	})
	b.Run("Default", func(b *testing.B) {
		n, written[0] = 0, false
		for b.Loop() {
			aop.SetValue(p, 42)
			if v, ok := aop.Result[int](p); !ok || v != 42 {
				b.Fatal(v, ok)
			}
		}
	})
	b.Run("Explicit", func(b *testing.B) {
		n, written[0] = 0, false
		for b.Loop() {
			aop.SetResult(p, 0, 42)
			if v, ok := aop.Result[int](p, 0); !ok || v != 42 {
				b.Fatal(v, ok)
			}
		}
	})
}
