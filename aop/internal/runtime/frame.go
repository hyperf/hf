// Package runtime connects HF-generated wrappers to their synchronous aspects.
// Application code uses the aop package.
package runtime

import "context"

// Meta describes the original declaration, before weaving.
type Meta struct {
	Package    string
	Receiver   string
	Method     string
	HasContext bool
	HasError   bool
}

func (m Meta) Name() string {
	name := m.Method
	if m.Receiver != "" {
		name = "(" + m.Receiver + ")." + name
	}
	if m.Package != "" {
		name = m.Package + "." + name
	}
	return name
}

// Point belongs to one invocation of a single aspect. It expires at Close.
type Point struct{ f *invocation }

type state uint8

const (
	fresh state = iota
	ready
	running
)

// Frame owns one call to an aspect. Copies share the same lifetime. The
// generated wrapper publishes its typed results only after an attempt returns.
type Frame struct{ inv *invocation }

// Keep the target separate from the continuation. An interface method
// can retain the receiver, but must not make the callback's captures escape.
type target struct {
	meta     *Meta
	receiver *any
}

type invocation struct {
	state    state
	target   *target
	written  []bool
	slots    []Slot
	resolved []any

	// Reading the default separately keeps callCtx from being captured
	// by another closure when the aspect also reads and replaces a slice.
	currentContext func() context.Context
	call           func() error
	callCtx        func(context.Context) error
}

// Start binds a continuation that reads its arguments from the wrapper.
// Return the frame by value so the wrapper can keep closures and slots on its stack.
func Start(meta *Meta, written []bool, call func() error, slots ...Slot) Frame {
	return StartFull(meta, nil, written, call, nil, nil, slots...)
}

// StartFull binds a receiver and exactly one of call and callCtx.
func StartFull(meta *Meta, recv any, written []bool, call func() error, ctx context.Context, callCtx func(context.Context) error, slots ...Slot) Frame {
	if meta == nil || (call == nil) == (callCtx == nil) {
		panic("aop: StartFull requires metadata and exactly one continuation")
	}
	return Frame{&invocation{
		target:         &target{meta: meta, receiver: &recv},
		written:        written,
		slots:          slots,
		currentContext: func() context.Context { return ctx },
		call:           call,
		callCtx:        callCtx,
	}}
}

// StartContext reads the current argument on every default delegation.
// A one-shot override goes directly to call and never mutates the argument.
func StartContext(meta *Meta, recv any, written []bool, ctx *context.Context, call func(context.Context) error, slots ...Slot) Frame {
	if meta == nil || ctx == nil || call == nil {
		panic("aop: StartContext requires metadata, a context address and a continuation")
	}
	return Frame{&invocation{
		target:         &target{meta: meta, receiver: &recv},
		written:        written,
		slots:          slots,
		currentContext: func() context.Context { return *ctx },
		callCtx:        call,
	}}
}

// Point opens this frame once. The caller must defer Close on the same frame.
func (f Frame) Point() Point {
	if f.inv == nil || f.inv.target == nil || f.inv.state != fresh {
		panic("aop: Point requires a fresh frame")
	}
	f.inv.state = ready
	return Point{f.inv}
}

// Close releases all application references and permanently invalidates the point.
func (f Frame) Close() {
	if f.inv != nil {
		*f.inv = invocation{}
	}
}

func (p Point) frame(op string) *invocation {
	if p.f == nil || p.f.target == nil {
		panic("aop: " + op + " outside aspect invocation")
	}
	if p.f.state != ready {
		p.f.fail(op, "reentrant point access")
	}
	return p.f
}

func (f *invocation) fail(op, reason string) {
	panic("aop: " + op + " on " + f.target.meta.Name() + ": " + reason)
}

// Meta returns the original target's metadata.
func (p Point) Meta() Meta { return *p.frame("Meta").target.meta }

// Proceed runs a fresh attempt using the current arguments.
func (p Point) Proceed() error {
	return p.frame("Proceed").proceed(nil)
}

// ProceedContext overrides the context for this attempt only.
func (p Point) ProceedContext(ctx context.Context) error {
	f := p.frame("ProceedContext")
	if f.callCtx == nil {
		f.fail("ProceedContext", "missing context continuation")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return f.proceed(ctx)
}

func (f *invocation) proceed(ctx context.Context) error {
	f.state = running
	defer func() {
		if f.state == running {
			f.state = ready
		}
	}()
	if f.call != nil {
		return f.call()
	}
	if ctx == nil {
		ctx = f.currentContext()
	}
	return f.callCtx(ctx)
}
