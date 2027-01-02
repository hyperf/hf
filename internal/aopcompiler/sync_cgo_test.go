package aopcompiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCgoSnapshot(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	out, err := exec.CommandContext(t.Context(), "go", "env", "CGO_ENABLED").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "1" {
		t.Skip("cgo disabled")
	}
	dir := t.TempDir()
	testModule(t, dir)
	const src = "package sub\nimport \"C\"\nvar _ C.int\nfunc Run() {}\n"
	target := filepath.Join(dir, "sub", "bridge.go")
	aspectFile := filepath.Join(dir, "asp", "asp.go")
	binding := filepath.Join(dir, "bind.go")
	const aspSrc = `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`
	const rule = `package sample
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Run, aop.WithAspect(aop.Func(asp.Trace)))
`
	writeOverlayFile(t, target, src)
	writeOverlayFile(t, aspectFile, aspSrc)
	writeOverlayFile(t, binding, rule)
	if err := Sync(dir, "./...", "check", nil); err == nil || !strings.Contains(err.Error(), "stale AOP snapshot") {
		t.Fatalf("missing cgo snapshot should be stale, got %v", err)
	}
	for _, mode := range []string{"sync", "check", "clean"} {
		if err := Sync(dir, "./...", mode, nil); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if mode == "clean" && string(got) != src || mode != "clean" && !strings.Contains(string(got), "// Woven order: asp.Trace") {
			t.Fatalf("%s: unexpected target contents: %s", mode, got)
		}
		if got, err := os.ReadFile(binding); err != nil || string(got) != rule {
			t.Fatalf("%s changed binding: %s (%v)", mode, got, err)
		}
	}
}
