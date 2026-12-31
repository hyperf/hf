package macro_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperf/hf/macro"
	"github.com/hyperf/hf/macroable"
)

func TestMixedRegistry(t *testing.T) {
	var r macro.Registry[string, int, string]
	var legacy *macroable.Registry[string, int, string] = &r
	if err := legacy.Register("repeat", func(s string, n int) (string, error) {
		return strings.Repeat(s, n), nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Call("repeat", "ab", 2); err != nil || got != "abab" {
		t.Fatal(got, err)
	}
	if err := r.Register("repeat", func(s string, n int) (string, error) {
		return strings.Repeat(strings.ToUpper(s), n), nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := legacy.Call("repeat", "ab", 2); err != nil || got != "ABAB" {
		t.Fatal(got, err)
	}
	var other macro.Registry[string, int, string]
	if _, err := other.Call("repeat", "ab", 2); !errors.Is(err, macro.ErrMissing) || !errors.Is(err, macroable.ErrMissing) {
		t.Fatalf("missing extension: %v", err)
	}
}
