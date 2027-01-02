package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An application binding into an independent module only opts in to its own
// rules. Keep the component's annotation listener available to those rules.
func TestAOPExternalBindingScope(t *testing.T) {
	root, hf := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	app, dep := filepath.Join(dir, "app"), filepath.Join(dir, "dep")
	runCmd(t, root, hf, "new", "--preset", "minimal", app, "example.org/app")
	if err := os.Mkdir(dep, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dep, "go.mod", "module example.org/dep\n\ngo 1.26.0\n\nrequire github.com/hyperf/hf v0.0.0\n")
	runCmd(t, app, "go", "mod", "edit", "-require=example.org/dep@v0.0.0", "-replace=example.org/dep=../dep")
	writeTestFile(t, dep, "dep.go", `package dep
import ("context"; "github.com/hyperf/hf/aop")
func ConfigProvider() map[string]any { return map[string]any{} }
func Own(n int) int { return n }
//hyperf:annotation Mark
func Tagged(n int) int { return n }
func Other(n int) int { return n }
type Mark struct{}
func double(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", 2*aop.Arg[int](p, "n"))
	return p.Proceed()
}
var _ = aop.Weave(Own, aop.WithAspect(aop.Func(double)))
var _ = aop.OnAnnotation[Mark](aop.Func(double))
`)
	writeTestFile(t, filepath.Join(app, "modules", "app"), "dep.go", `package app
//hyperf:component
import _ "example.org/dep"
`)
	writeTestFile(t, app, "main.go", `package main
import ("example.org/dep"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(dep.Other, aop.WithAnnotation(dep.Mark{})))
func main() { println(dep.Own(1), dep.Tagged(2), dep.Other(3)) }
`)
	runCmd(t, app, hf, "generate", ".")
	out := runCmd(t, app, hf, "aop", "check", "--json")
	var report aopCheckReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.OK ||
		len(report.Compile) != 1 || report.Compile[0].Target != "Other" || !report.Compile[0].Required ||
		len(report.Diagnostics) != 2 || !strings.Contains(out, "example.org/dep.Own") || !strings.Contains(out, "example.org/dep.Tagged") {
		t.Fatalf("expected only the external binding and two component warnings: %s", out)
	}
	// The injected runtime source can be physically inside the application
	// even though the target belongs to a separate module.
	temp := filepath.Join(app, "tmp")
	if err := os.Mkdir(temp, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temp)
	runCmd(t, app, hf, "build", ".")
	if got := strings.TrimSpace(runCmd(t, app, "./dist/app")); got != "1 2 6" {
		t.Fatalf("woven component returned %q, want 1 2 6", got)
	}
	writeTestFile(t, app, "main_test.go", `package main
import ("testing"; "example.org/dep")
func TestScope(t *testing.T) {
	if dep.Own(1) != 1 || dep.Tagged(2) != 2 || dep.Other(3) != 6 { t.Fatal("wrong binding scope") }
}
`)
	runCmd(t, app, hf, "test", "-coverpkg=example.org/dep", "-count=1", ".")
}

// A component can contain only declarations. Its dependency's targets do not
// appear in its local plan, but its original Require still runs at startup.
func TestAOPComponentCrossBindings(t *testing.T) {
	root, hf := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	app, dep := filepath.Join(dir, "app"), filepath.Join(dir, "dep")
	runCmd(t, root, hf, "new", "--preset", "minimal", app, "example.org/app")
	if err := os.MkdirAll(filepath.Join(dep, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dep, "go.mod", "module example.org/dep\n\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\n")
	runCmd(t, app, "go", "mod", "edit", "-require=example.org/dep@v0.0.0", "-replace=example.org/dep=../dep")
	writeTestFile(t, filepath.Join(app, "modules", "app"), "dep.go", `package app
//hyperf:component
import _ "example.org/dep"
`)
	writeTestFile(t, filepath.Join(dep, "sub"), "sub.go", `package sub
import ("context"; "github.com/hyperf/hf/aop")
func Name() string { return "plain" }
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	const src = `package dep
import ("example.org/dep/sub"; "github.com/hyperf/hf/aop")
func ConfigProvider() map[string]any { return map[string]any{} }
var _ = `
	const direct = "aop.Weave(sub.Name, aop.WithAspect(aop.Func(sub.Trace)))"
	const match = `aop.Weave(aop.Match("Name").In("example.org/dep/sub"), aop.WithAspect(aop.Func(sub.Trace)))`
	writeTestFile(t, dep, "dep.go", src+direct)
	runCmd(t, app, hf, "generate", ".")
	out := runCmd(t, app, hf, "aop", "check", "--json")
	var report aopCheckReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.OK || len(report.Compile) != 0 ||
		len(report.Diagnostics) != 1 || !strings.Contains(out, "dependency_binding") ||
		!strings.Contains(out, "example.org/dep/sub.Name") || !strings.Contains(out, "dep.go:4") {
		t.Fatalf("missing optional cross-package component warning: %s", out)
	}
	runCmdFail(t, app, hf, "dependency_binding", "aop", "check", "--strict")
	writeTestFile(t, dep, "dep.go", src+"aop.Require("+direct+", "+match+")")
	for _, args := range [][]string{{"generate"}, {"aop", "check", "--strict"}, {"build"}} {
		runCmdFail(t, app, hf, "required binding on example.org/dep/sub.Name", args...)
	}
	runCmdFail(t, app, hf, "Match", "aop", "check", "--json")
	if _, err := os.Stat(filepath.Join(app, "dist")); !os.IsNotExist(err) {
		t.Fatalf("unexpected dist after blocked build: %v", err)
	}
}
