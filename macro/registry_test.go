package macro

import (
	"errors"
	"sync"
	"testing"
)

func TestLocalMacros(t *testing.T) {
	var r, other Registry[int, int, int]
	plus := func(x, y int) (int, error) { return x + y, nil }
	if r.Register("sum", nil) == nil || r.Register("", plus) == nil {
		t.Fatal("invalid registration")
	}
	if err := r.Register("sum", func(x, y int) (int, error) { return x + y, r.Register("sum", plus) }); err != nil {
		t.Fatal(err)
	}
	if v, err := r.Call("sum", 4, 5); v != 9 || err != nil {
		t.Fatal(v, err)
	}
	if _, err := other.Call("sum", 4, 5); !errors.Is(err, ErrMissing) || other.Has("sum") {
		t.Fatal("registry leaked")
	}
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			if i%2 == 0 {
				if err := r.Register("sum", plus); err != nil {
					t.Error(err)
				}
			}
			if v, err := r.Call("sum", i, 2); err != nil || v != i+2 || !r.Has("sum") {
				t.Error(i)
			}
		})
	}
	wg.Wait()
}

func TestReplaceMacro(t *testing.T) {
	var r Registry[int, int, int]
	for _, factor := range []int{2, 3} {
		if err := r.Register("scale", func(x, y int) (int, error) { return (x + y) * factor, nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := r.Call("scale", 1, 2); err != nil || got != 3*factor {
			t.Fatalf("got %v, %v", got, err)
		}
	}
}
