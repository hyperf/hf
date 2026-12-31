// Package macroable binds typed extension functions within one application.
// New callers can import [github.com/hyperf/hf/macro] for the same registry.
package macroable

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

var ErrMissing = errors.New("macroable: unknown macro")

// Registry's zero value is ready for use. T is the explicit receiver,
// A is an argument or argument struct, and R is the result.
type Registry[T, A, R any] struct {
	mu    sync.RWMutex
	funcs map[string]func(T, A) (R, error)
}

// Register replaces an existing entry. Calls already in flight keep the old function.
func (r *Registry[T, A, R]) Register(name string, fn func(T, A) (R, error)) error {
	if strings.TrimSpace(name) == "" || fn == nil {
		return errors.New("macroable: missing name or function")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.funcs == nil {
		r.funcs = make(map[string]func(T, A) (R, error))
	}
	r.funcs[name] = fn
	return nil
}
func (r *Registry[T, A, R]) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.funcs[name] != nil
}
func (r *Registry[T, A, R]) Call(name string, receiver T, arg A) (R, error) {
	r.mu.RLock()
	fn := r.funcs[name]
	r.mu.RUnlock()
	if fn == nil {
		var zero R
		return zero, fmt.Errorf("%w: %s", ErrMissing, name)
	}
	return fn(receiver, arg)
}
