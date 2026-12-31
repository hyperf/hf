// Package viewengine preserves the original Blade template entry point.
// New callers can use [github.com/hyperf/hf/view/blade] directly.
package viewengine

import (
	"github.com/hyperf/hf/view"
	"github.com/hyperf/hf/view/blade"
)

// Blade converts a trusted template set using [blade.New].
func Blade(files map[string]string) (*view.Renderer, error) {
	return blade.New(files)
}
