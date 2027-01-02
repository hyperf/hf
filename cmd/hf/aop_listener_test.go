package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func aopPolicyModules(t *testing.T) (bin, dir, ext string) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires child Go builds")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(t.TempDir(), "hf.exe")
	runCmd(t, root, "go", "build", "-o", bin, "./cmd/hf")
	dir, ext = t.TempDir(), t.TempDir()
	writeTestFile(t, dir, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
require example.org/policy v0.0.0
replace example.org/policy => %q
`, filepath.ToSlash(root), filepath.ToSlash(ext)))
	writeTestFile(t, ext, "go.mod", "module example.org/policy\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\n")
	return bin, dir, ext
}

// Only a direct import from service makes the policy listeners visible.
// The service never imports the separate implementation package.
func TestAOPListenerScope(t *testing.T) {
	bin, dir, ext := aopPolicyModules(t)
	for root, packages := range map[string][]string{ext: {"left", "right", "impl"}, dir: {"relay", "service"}} {
		for _, pkg := range packages {
			if err := os.Mkdir(filepath.Join(root, pkg), 0755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, pkg := range []string{"left", "right"} {
		writeTestFile(t, ext, pkg+"/tag.go", "package "+pkg+"\ntype Tag struct { Name string }\n")
	}
	const impl = `package impl
import (
	"context"
	"example.org/policy/left"
	"example.org/policy/right"
	a "github.com/hyperf/hf/aop"
)
func Left(_ context.Context, p a.Point) error {
	tag, _ := a.Annotation[left.Tag](p)
	print("l", tag.Name)
	return p.Proceed()
}
type trace struct{}
func Right() trace { return trace{} }
func (trace) Process(_ context.Context, p a.Point) error {
	tag, _ := a.Annotation[right.Tag](p)
	print("r", tag.Name)
	return p.Proceed()
}
`
	writeTestFile(t, ext, "impl/impl.go", impl)
	const policy = `package policy
import (
	"example.org/policy/impl"
	"example.org/policy/left"
	"example.org/policy/right"
	a "github.com/hyperf/hf/aop"
)
type Left = left.Tag
var _ = a.OnAnnotation[right.Tag](impl.Right())
`
	const registration = "var _ = a.OnAnnotation[Left](a.Func(impl.Left))\n"
	writeTestFile(t, ext, "policy.go", policy+registration)
	writeTestFile(t, dir, "relay/relay.go", "package relay\nimport _ \"example.org/policy\"\n")
	writeTestFile(t, dir, "main.go", `package main
import (
	"example.org/app/service"
	_ "example.org/policy"
)
func main() { service.Read() }
`)
	writeTestFile(t, dir, "service/read.go", `package service
import (
	_ "example.org/app/relay"
	_ "example.org/policy/left"
	_ "example.org/policy/right"
)
//hyperf:annotation left.Tag Name="a"
//hyperf:annotation right.Tag Name="b"
func Read() { print("R") }
`)
	const enable = "package service\nimport _ \"example.org/policy\"\n"
	writeTestFile(t, dir, "service/tagged.go", "//go:build listen\n\n"+enable)
	check := func(want string, flags ...string) {
		t.Helper()
		args := append([]string{"go", "run"}, flags...)
		if got := runCmd(t, dir, bin, append(args, ".")...); got != want {
			t.Fatalf("hf %v .: got %q, want %q", args, got, want)
		}
	}
	check("R")
	check("larbR", "-tags=listen", "-trimpath")
	check("R")

	// The external test's imports do not leak into the package under test.
	writeTestFile(t, dir, "service/read_test.go", `package service_test
import (
	"testing"
	"example.org/app/service"
	_ "example.org/policy"
	_ "example.org/policy/left"
)
//hyperf:annotation left.Tag Name="t"
func call() { service.Read() }
func TestCall(t *testing.T) { print(">"); call(); print("<") }
`)
	checkTest := func(want string) {
		t.Helper()
		if got := runCmd(t, dir, bin, "go", "test", "-v", "-count=1", "./service"); !strings.Contains(got, want) {
			t.Fatalf("test missing %q:\n%s", want, got)
		}
	}
	checkTest(">ltR<")
	writeTestFile(t, dir, "service/enable_test.go", enable)
	checkTest(">ltlarbR<")
	check("R")

	writeTestFile(t, dir, "service/enable.go", enable)
	check("larbR", "-tags=listen") // Two imports, one registration.
	for _, tc := range []struct{ cmd, query, want string }{
		{"explain", "Read", "policy.go:"},
		{"usages", "impl.Left", "service.Read"},
		{"usages", "right.Tag", "service.Read"},
		{"preview", "Read", "HF_AOP_Bridge_"},
	} {
		got := runCmd(t, dir, bin, "aop", tc.cmd, "./service", tc.query)
		if !strings.Contains(got, tc.want) {
			t.Fatalf("%s %s missing %q:\n%s", tc.cmd, tc.query, tc.want, got)
		}
	}
	runCmdFail(t, dir, bin, "ambiguous", "aop", "usages", "./service", "Tag")

	// Keep the dependency's exported API fixed while changing its private rules.
	writeTestFile(t, ext, "policy.go", policy)
	check("rbR")
	writeTestFile(t, ext, "policy.go", policy+registration)
	check("larbR")
	// The Go compiler drops this branch. Point analysis must still see the edit.
	broken := strings.Replace(impl, `print("r", tag.Name)`, `if false { _ = a.Arg[int](p, "missing") }
	print("r", tag.Name)`, 1)
	writeTestFile(t, ext, "impl/impl.go", broken)
	runCmdFail(t, dir, bin, `missing parameter "missing"`, "go", "run", ".")
	writeTestFile(t, ext, "impl/impl.go", impl)
	writeTestFile(t, dir, "service/conflict.go", `package service
import (
	"context"
	"example.org/policy/left"
	a "github.com/hyperf/hf/aop"
)
func local(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.OnAnnotation[left.Tag](a.Func(local))
`)
	cmd := exec.CommandContext(t.Context(), bin, "go", "build", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "conflict.go:") || !strings.Contains(string(out), "policy.go:") {
		t.Fatalf("expected both listener locations, got %v\n%s", err, out)
	}
}

// The external test imports the package as compiled with its internal tests.
func TestAOPTestListener(t *testing.T) {
	bin, dir, ext := aopPolicyModules(t)
	writeTestFile(t, ext, "alias.go", "package alias\nimport \"context\"\ntype Ctx = context.Context\n")
	writeTestFile(t, dir, "service.go", "package service\ntype Tag struct{}\n")
	writeTestFile(t, dir, "internal_test.go", `package service
import (
	"example.org/policy"
	a "github.com/hyperf/hf/aop"
)
func before(_ alias.Ctx, p a.Point) error { print("before:"); return p.Proceed() }
var _ = a.OnAnnotation[Tag](a.Func(before))
`)
	writeTestFile(t, dir, "external_test.go", `package service_test
import (
	"testing"
	_ "example.org/app"
)
//hyperf:annotation service.Tag
func run(){print("run")}
func TestCall(t *testing.T){print(">");run();print("<")}
`)
	// A cross-package binding targeting service must not suppress either test import.
	if err := os.MkdirAll(filepath.Join(dir, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "asp"), "asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Passthrough(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeTestFile(t, dir, "service.go", "package service\ntype Tag struct{}\nfunc Target(){}\n")
	writeTestFile(t, dir, "external_bind_test.go", `package service_test
import ("example.org/app"; "example.org/app/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(service.Target, aop.WithAspect(aop.Func(asp.Passthrough)))
`)
	if out := runCmd(t, dir, bin, "test", "-v", "-count=1", "."); !strings.Contains(out, ">before:run<") {
		t.Fatal(out)
	}
}

func TestAOPImportedWovenAdvice(t *testing.T) {
	bin, dir, ext := aopPolicyModules(t)
	if err := os.Mkdir(filepath.Join(dir, "policy"), 0755); err != nil {
		t.Fatal(err)
	}
	const policy = `package policy
import (
	"context"
	a "github.com/hyperf/hf/aop"
)
type Mark struct{}
type Trace struct{}
//hyperf:annotation Mark
func Unbound() {}
func inner(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.OnAnnotation[Trace](a.Func(inner))
//hyperf:annotation Trace
func Wrap(_ context.Context, p a.Point) error { return p.Proceed() }
`
	writeTestFile(t, dir, "policy/policy.go", policy)
	const app = `package main
import (
	"example.org/app/policy"
	a "github.com/hyperf/hf/aop"
)
var _ = a.Weave(main, a.WithAspect(a.Func(policy.Wrap)))
func main(){}
`
	writeTestFile(t, dir, "main.go", app)
	if out := runCmd(t, dir, bin, "aop", "preview", "./policy", "Unbound"); !strings.Contains(out, "metadata only") || strings.Contains(out, "hf_body") {
		t.Fatal(out)
	}
	if out := runCmd(t, dir, bin, "aop", "preview", "./policy", "Wrap"); !strings.Contains(out, "hf_body0") {
		t.Fatal(out)
	}
	runCmdFail(t, dir, bin, "cannot use woven function", "go", "build", ".")
	runCmdFail(t, dir, bin, "cannot use woven function", "aop", "explain", ".", "main")

	// In an unselected dependency the same annotation does not weave Wrap.
	writeTestFile(t, ext, "policy.go", policy)
	writeTestFile(t, dir, "main.go", strings.Replace(app, "example.org/app/policy", "example.org/policy", 1))
	runCmd(t, dir, bin, "go", "build", ".")
	runCmd(t, dir, bin, "aop", "explain", ".", "main")
	runCmd(t, dir, "go", "work", "init", ".", ext)
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	runCmd(t, dir, bin, "go", "build", ".")
	runCmd(t, dir, bin, "aop", "explain", ".", "main")
}
