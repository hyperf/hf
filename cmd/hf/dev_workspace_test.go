package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevWorkspaceCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("requires child Go builds")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	app, lib, hf := filepath.Join(dir, "app"), filepath.Join(dir, "lib"), filepath.Join(dir, "hf.exe")
	runCmd(t, "../..", "go", "build", "-o", hf, "./cmd/hf")
	runCmd(t, dir, hf, "new", "--preset", "minimal", app, "example.org/app")
	if err := os.Mkdir(lib, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(app, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, lib, "go.mod", "module example.org/lib\n\ngo 1.26.0\n")
	writeTestFile(t, lib, "lib.go", "package lib\nfunc Value() int {return 0}\n")
	writeTestFile(t, filepath.Join(app, "asp"), "asp.go", `package asp
import ("context";"github.com/hyperf/hf/aop")
func Override(_ context.Context, p aop.Point) error { aop.SetValue(p, 2); return nil }
`)
	runCmd(t, app, "go", "mod", "edit", "-require=example.org/lib@v0.0.0", "-replace=example.org/lib=../lib")
	writeTestFile(t, app, "main.go", `package main
import ("example.org/app/asp"; "example.org/lib"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(lib.Value, aop.WithAspect(aop.Func(asp.Override))))
func main() { println(lib.Value()) }
`)
	runCmd(t, app, hf, "generate", ".")
	runCmd(t, dir, "go", "work", "init", "./app", "./lib")
	for _, work := range []string{"", filepath.Join(dir, "go.work")} {
		t.Setenv("GOWORK", work)
		if got := runCmd(t, app, hf, "aop", "check", "--strict", "--json"); !strings.Contains(got, `"required":true`) {
			t.Fatalf("GOWORK=%q: missing required binding: %s", work, got)
		}
		if got := strings.TrimSpace(runCmd(t, app, hf, "serve")); got != "2" {
			t.Fatalf("GOWORK=%q: serve got %q, want 2", work, got)
		}
	}
	// Stale .hf/aop bindings in the workspace root are rejected with a migration error.
	legacy := filepath.Join(dir, ".hf/aop/example.org/lib")
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, legacy, "bind.go", "package lib\n")
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	for _, args := range [][]string{{"aop", "check", "--strict"}, {"go", "build", "."}, {"build"}, {"test", "."}, {"serve"}} {
		runCmdFail(t, app, hf, ".hf/aop bindings are no longer supported", args...)
	}
}
