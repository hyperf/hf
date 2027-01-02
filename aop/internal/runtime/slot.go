package runtime

import "strconv"

const (
	argumentSlot   = -1
	annotationSlot = -2
)

// Slot binds one argument, result or annotation used by an aspect.
// Arguments and results point to storage of the exact declared type.
type Slot struct {
	name  string
	index int
	value any
}

// Input binds a named argument by address.
func Input[T any](name string, ptr *T) Slot {
	if name == "" || name == "_" || ptr == nil {
		panic("aop: Input requires a named argument and a non-nil address")
	}
	return Slot{name: name, index: argumentSlot, value: ptr}
}

// Output binds a business result by address. A trailing error has no slot.
func Output[T any](index int, ptr *T) Slot {
	if index < 0 || ptr == nil {
		panic("aop: Output requires a non-negative index and a non-nil address")
	}
	return Slot{index: index, value: ptr}
}

type annotation[A any] struct{ value A }

// Ann binds annotation data without dereferencing it or calling its fields.
func Ann[A any](value A) Slot {
	return Slot{index: annotationSlot, value: annotation[A]{value}}
}

// Annotation returns the annotation of exactly the requested type, if present.
// Lazy providers (used by dynamic fallback wrappers) are evaluated at most once
// per invocation in f.resolved without mutating f.slots, only when read.
func Annotation[A any](p Point) (A, bool) {
	f := p.frame("Annotation")
	slots := f.slots
	for i := range slots {
		if slots[i].index != annotationSlot {
			continue
		}
		if a, ok := slots[i].value.(annotation[A]); ok {
			return a.value, true
		}
		if a, ok := slots[i].value.(annotation[func() A]); ok && a.value != nil {
			if i < len(f.resolved) {
				if cached, ok := f.resolved[i].(annotation[A]); ok {
					return cached.value, true
				}
			}
			v := a.value()
			if f.target != nil {
				if f.resolved == nil {
					f.resolved = make([]any, len(slots))
				}
				f.resolved[i] = annotation[A]{v}
			}
			return v, true
		}
	}
	var zero A
	return zero, false
}

// Receiver returns the concrete receiver or an interface it implements.
func Receiver[T any](p Point) T {
	f := p.frame("Receiver")
	recv, ok := (*f.target.receiver).(T)
	if !ok {
		f.fail("Receiver", "missing or incompatible receiver")
	}
	return recv
}

// Most aspects bind only a couple of values. Scan them instead of building a
// map per call. A non-nil *T may itself point to a typed nil or a nil interface.
func address[T any](f *invocation, op, name string, index int) *T {
	for _, s := range f.slots {
		if s.index == index && s.name == name {
			if ptr, ok := s.value.(*T); ok && ptr != nil {
				return ptr
			}
			break
		}
	}
	if index == argumentSlot {
		f.fail(op, "missing or incompatible argument "+strconv.Quote(name))
	}
	f.fail(op, "missing or incompatible result "+strconv.Itoa(index))
	return nil
}

// Arg reads a named argument.
func Arg[T any](p Point, name string) T {
	return *address[T](p.frame("Arg"), "Arg", name, argumentSlot)
}

// SetArg changes this layer's argument for subsequent attempts.
func SetArg[T any](p Point, name string, value T) {
	ptr := address[T](p.frame("SetArg"), "SetArg", name, argumentSlot)
	*ptr = value
}

func result[T any](p Point, op string, index []int) (*T, *bool) {
	f := p.frame(op)
	i := 0
	if len(index) != 0 {
		i = index[0]
	}
	if len(index) > 1 || i < 0 || i >= len(f.written) {
		f.fail(op, "invalid result index")
	}
	return address[T](f, op, "", i), &f.written[i]
}

// Result distinguishes an unwritten slot from an explicit zero value.
func Result[T any](p Point, index []int) (T, bool) {
	ptr, written := result[T](p, "Result", index)
	if !*written {
		var zero T
		return zero, false
	}
	return *ptr, true
}

// SetResult writes one business result, leaving all other slots unchanged.
func SetResult[T any](p Point, value T, index []int) {
	ptr, written := result[T](p, "SetResult", index)
	*ptr, *written = value, true
}
