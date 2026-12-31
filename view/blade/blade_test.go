package blade_test

import (
	"testing"

	"github.com/hyperf/hf/view/blade"
)

func TestIncludeEscapesURLAndText(t *testing.T) {
	r, err := blade.New(map[string]string{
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
}

func TestBladeIncludes(t *testing.T) {
	r, err := blade.New(map[string]string{
		"notice":    `@if ($active)@include('part.user')@else blocked @endif`,
		"part.user": `<b>{{ $name }}</b>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for active, want := range map[bool]string{true: "<b>&lt;name&gt;</b>", false: " blocked "} {
		got, err := r.Render("notice", map[string]any{"name": "<name>", "active": active})
		if got != want || err != nil {
			t.Fatal(got, err)
		}
	}
}

func TestUnsupportedBlade(t *testing.T) {
	for _, input := range []string{`@php foo @endphp`, `{!! $raw !!}`, `<?php echo 1; ?>`, `<x-card/>`, `@custom('a')`, `{{ $order->name }}`, `@if($bad)`, `@slot('name')`, `{{.Go}}`} {
		if _, err := blade.New(map[string]string{"test": input}); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}
