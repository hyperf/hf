// Package aoptest runs individual aspects without weaving a target.
package aoptest

import (
	"context"
	"fmt"
	"unsafe"

	"github.com/hyperf/hf/aop"
	"github.com/hyperf/hf/aop/internal/runtime"
)

type config struct {
	meta    aop.Meta
	recv    any
	proceed func(context.Context) error
	slots   []runtime.Slot
	seen    map[any]bool // argument names and annotation type keys
	storage []binding
	zero    []func()
	written []bool
}

// Option configures a Run. The last metadata, receiver and callback options win.
type Option func(*config)

// WithMeta replaces the target metadata. The default target is TestTarget
// with both a leading context and a trailing error.
func WithMeta(m aop.Meta) Option {
	return func(c *config) { c.meta = m }
}

// WithReceiver supplies the target receiver.
func WithReceiver(recv any) Option {
	return func(c *config) { c.recv = recv }
}

// Compare byte ranges, not typed pointers. An argument and a result can
// alias through a pointer conversion or a field of the same struct.
type binding struct {
	base unsafe.Pointer
	size uintptr
}

func checkStorage[T any](c *config, ptr *T) {
	size := unsafe.Sizeof(*ptr)
	if size == 0 {
		return
	}
	for _, b := range c.storage {
		start, other := uintptr(unsafe.Pointer(ptr)), uintptr(b.base)
		if start < other+b.size && other < start+size {
			panic("aoptest: use a distinct variable for each argument and result")
		}
	}
	c.storage = append(c.storage, binding{unsafe.Pointer(ptr), size})
}

// WithArg binds a named argument to ptr. Even a context argument is independent
// of the context passed to Run.
func WithArg[T any](name string, ptr *T) Option {
	return func(c *config) {
		if ptr == nil || name == "" || name == "_" || c.seen[name] {
			panic(fmt.Sprintf("aoptest.WithArg: invalid binding for %q", name))
		}
		c.seen[name] = true
		checkStorage(c, ptr)
		c.slots = append(c.slots, runtime.Input(name, ptr))
	}
}

// WithResult binds a result to ptr. Register results in order starting at zero.
// Run clears each result on entry and before each simulated call.
func WithResult[T any](index int, ptr *T) Option {
	return func(c *config) {
		if ptr == nil || index != len(c.zero) {
			panic(fmt.Sprintf("aoptest.WithResult: invalid binding at index %d", index))
		}
		checkStorage(c, ptr)
		c.slots = append(c.slots, runtime.Output(index, ptr))
		c.zero = append(c.zero, func() {
			var zero T
			*ptr = zero
		})
	}
}

// WithAnnotation supplies a single concrete annotation of type A.
func WithAnnotation[A any](value A) Option {
	return func(c *config) {
		var key *A
		if c.seen[key] {
			panic(fmt.Sprintf("aoptest.WithAnnotation: duplicate annotation %T", value))
		}
		c.seen[key] = true
		c.slots = append(c.slots, runtime.Ann(value))
	}
}

// WithProceed supplies the simulated target. A nil callback restores the
// default, which returns nil. Any normal return publishes all bound results.
func WithProceed(fn func(context.Context) error) Option {
	return func(c *config) { c.proceed = fn }
}

func (c *config) resetResults() {
	clear(c.written)
	for _, zero := range c.zero {
		zero()
	}
}

func (c *config) call(ctx context.Context) error {
	c.resetResults()
	returned := false
	defer func() {
		if !returned {
			c.resetResults()
		}
	}()
	var err error
	if c.proceed != nil {
		err = c.proceed(ctx)
	}
	for i := range c.written {
		c.written[i] = true
	}
	returned = true
	return err
}

// Run synchronously calls aspect.Process with a fresh point, using
// context.Background for a nil ctx. It returns the aspect's error directly,
// even for targets without an error result. Panics propagate unchanged.
func Run(ctx context.Context, aspect aop.Aspect, opts ...Option) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c := config{
		meta: aop.Meta{Method: "TestTarget", HasContext: true, HasError: true},
		seen: make(map[any]bool),
	}
	for _, opt := range opts {
		opt(&c)
	}
	c.written = make([]bool, len(c.zero))
	c.resetResults()

	frame := runtime.StartFull((*runtime.Meta)(&c.meta), c.recv, c.written, nil, ctx, c.call, c.slots...)
	defer frame.Close()
	return aspect.Process(ctx, aop.Point(frame.Point()))
}
