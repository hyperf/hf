package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Required module-local and cross-package bindings must survive both ambient
// and explicit go.work discovery, including the artifact shipped by hf build.
func TestAOPWorkspaceKeepsRequiredModuleBinding(t *testing.T) {
	_, bin := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	runCmd(t, dir, bin, "new", "--preset", "minimal", app, "example.org/app")
	if err := os.MkdirAll(filepath.Join(app, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(app, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(app, "asp"), "asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Double(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", 2*aop.Arg[int](p, "n"))
	return p.Proceed()
}
`)
	writeTestFile(t, filepath.Join(app, "sub"), "sub.go", "package sub\nfunc Read(n int) int { return n }\n")
	writeTestFile(t, app, "main.go", `package main
import ("example.org/app/asp"; "example.org/app/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(sub.Read, aop.WithAspect(aop.Func(asp.Double))))
func main(){ println(sub.Read(2)) }
`)
	writeTestFile(t, app, "main_test.go", `package main
import ("testing"; "example.org/app/sub")
func TestRequired(t *testing.T) { if n:=sub.Read(2); n!=4 { t.Fatalf("sub.Read(2) = %d, want 4", n) } }
`)
	runCmd(t, app, bin, "generate", ".")
	writeTestFile(t, dir, "go.work", "go 1.26.0\nuse ./app\n")
	for _, work := range []string{"", filepath.Join(dir, "go.work")} {
		t.Setenv("GOWORK", work)
		if got := runCmd(t, app, bin, "aop", "check", "--strict", "--json"); !strings.Contains(got, `"required":true`) {
			t.Fatalf("GOWORK=%q: missing required binding in %s", work, got)
		}
		runCmd(t, app, bin, "test", "-count=1", ".")
		runCmd(t, app, bin, "build", "--force", ".")
		runCmd(t, app, bin, "go", "build", "-o", "../standalone.exe", ".")
		for _, args := range [][]string{{bin, "run", "probe"}, {"./dist/app"}, {"../standalone.exe"}} {
			if got := strings.TrimSpace(runCmd(t, app, args[0], args[1:]...)); got != "4" {
				t.Fatalf("GOWORK=%q: %v returned %q; missing required binding", work, args, got)
			}
		}
	}
}
