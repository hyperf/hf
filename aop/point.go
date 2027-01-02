package aop

import (
	"context"
	"fmt"

	"github.com/hyperf/hf/aop/internal/runtime"
)

// Aspect controls one layer of a call. Process may skip the next layer or
// invoke it repeatedly in sequence. Return p.Proceed() to pass its error on.
type Aspect interface {
	Process(ctx context.Context, p Point) error
}

// Func adapts a function to Aspect. HF requires a named function declaration
// or a concrete instantiation of one and calls it directly in woven code.
type Func func(ctx context.Context, p Point) error

// Process calls f with the current context and point.
func (f Func) Process(ctx context.Context, p Point) error { return f(ctx, p) }

// RequireError embeds a signature constraint in a struct aspect. Embed it
// by value to require error as the last result of every target declaration.
type RequireError struct{}

// RequireContext embeds a signature constraint in a struct aspect. Embed it
// by value to require context.Context as the first non-receiver parameter.
type RequireContext struct{}

// Meta describes the target declaration and its context and error channels.
type Meta struct {
	Package    string
	Receiver   string
	Method     string
	HasContext bool
	HasError   bool
}

type handle = runtime.Point

// Point is valid only during the current synchronous Process call. Unwoven
// same-package helpers, unwoven aspect methods and local aliases stay on the
// zero-allocation fast path. Synchronous cross-package, interface, callback or
// variable-key uses fall back to full dynamic slots for that layer.
// Do not pass Point to a woven same-package helper, retain it,
// use it in a goroutine or write/delegate from deferred code. HF checks
// statically known calls. Callers must enforce these rules for opaque callbacks.
type Point handle

// Meta returns the original target's metadata.
func (p Point) Meta() Meta { return Meta(handle(p).Meta()) }

// Proceed runs a fresh attempt with the current arguments.
func (p Point) Proceed() error { return handle(p).Proceed() }

// ProceedContext overrides the context for this attempt only.
// A nil context selects context.Background().
func (p Point) ProceedContext(ctx context.Context) error {
	return handle(p).ProceedContext(ctx)
}

// Receiver returns the target method's receiver. T must be the exact
// receiver type or an interface it implements.
func Receiver[T any](p Point) T { return runtime.Receiver[T](handle(p)) }

// Arg reads a parameter by its declared name. A variable name selects dynamic
// slots for this layer. T must match exactly. Use a slice for a variadic parameter.
func Arg[T any](p Point, name string) T { return runtime.Arg[T](handle(p), name) }

// Setters reached through function values can bypass static Point checks.
// Reject the handle before changing the slot or its written flag.
func checkSlotValue(value any) {
	switch value.(type) {
	case Point, *Point:
		panic("aop: cannot store Point as an argument or result")
	}
}

// SetArg replaces a parameter for subsequent calls from this layer, including
// between retries. The same name and type constraints as Arg apply.
func SetArg[T any](p Point, name string, value T) {
	checkSlotValue(value)
	runtime.SetArg(handle(p), name, value)
}

// Result returns a business result and whether it was written in this round.
// The index defaults to zero and excludes a trailing error. HF checks constant
// indexes at compile time. A variable index selects dynamic slots for this layer.
// Pass at most one index without slice expansion. T must match exactly.
func Result[T any](p Point, index ...int) (T, bool) {
	return runtime.Result[T](handle(p), index)
}

// SetResult writes the zero-based business result at index. Keep the
// index before the value so calls with two integer arguments are unambiguous.
func SetResult[T any](p Point, index int, value T) {
	checkSlotValue(value)
	runtime.SetResult(handle(p), value, []int{index})
}

// SetValue writes the first business result, including a zero value or nil.
func SetValue[T any](p Point, value T) {
	checkSlotValue(value)
	runtime.SetResult(handle(p), value, nil)
}

// UnhandledError is the panic value when an error escapes the outermost
// aspect of a target without a trailing error result.
type UnhandledError struct {
	Meta Meta
	Err  error
}

func (e UnhandledError) Error() string {
	return fmt.Sprintf("aop: %s has no error result: %v", runtime.Meta(e.Meta).Name(), e.Err)
}

func (e UnhandledError) Unwrap() error { return e.Err }
