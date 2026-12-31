// Package macro provides application-local registries of typed extensions.
package macro

import "github.com/hyperf/hf/macroable"

// ErrMissing identifies a call to an unregistered extension.
var ErrMissing = macroable.ErrMissing

// Registry binds names to functions with receiver T, argument A and result R.
// Its zero value is ready for use. Share a pointer once registration starts.
type Registry[T, A, R any] = macroable.Registry[T, A, R]
