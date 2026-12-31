package blade_test

import (
	"testing"

	"github.com/hyperf/hf/view"
	"github.com/hyperf/hf/view/blade"
	"github.com/hyperf/hf/viewengine"
)

func TestRendererCompatibility(t *testing.T) {
	for _, newRenderer := range []func(map[string]string) (*view.Renderer, error){blade.New, viewengine.Blade} {
		r, err := newRenderer(map[string]string{
			"home": `@include('link')`,
			"link": `<a href="{{ $target }}">{{ $label }}</a>`,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Render("home", map[string]string{"target": "javascript:alert(1)", "label": "<read>"})
		if err != nil || got != `<a href="#ZgotmplZ">&lt;read&gt;</a>` {
			t.Fatalf("rendered %q, %v", got, err)
		}
		if _, err := newRenderer(map[string]string{"home": `{!! $raw !!}`}); err == nil {
			t.Fatal("accepted raw output")
		}
	}
}
