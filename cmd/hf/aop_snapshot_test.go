package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPLocalSnapshotWithCrossBindings(t *testing.T) {
	bin, dir, ext := aopPolicyModules(t)
	if err := os.MkdirAll(filepath.Join(dir, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "asp"), "asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	const local = `package sub
import ("context"; "github.com/hyperf/hf/aop")
func Read() {}
func audit(_ context.Context, p aop.Point) error { return p.Proceed() }
var _ = aop.Weave(Read, aop.WithAspect(aop.Func(audit)))
`
	const dep = "package policy\nfunc Read() {}\n"
	writeTestFile(t, filepath.Join(dir, "sub"), "bind.go", local)
	writeTestFile(t, ext, "policy.go", dep)
	writeTestFile(t, dir, "app.go", "package app\nimport (_ \"example.org/app/sub\"; _ \"example.org/policy\")\n")
	runCmd(t, dir, bin, "aop", "sync", "./...")

	// Adding cross-package bindings in the root package changes the woven order
	// of sub.Read without editing sub/bind.go.
	const rule = `package app
import (
	"example.org/app/asp"
	"example.org/app/sub"
	"example.org/policy"
	"github.com/hyperf/hf/aop"
)
var _ = aop.Weave(sub.Read, aop.WithAspect(aop.Func(asp.Trace)), aop.WithPriority(10))
var _ = aop.Weave(policy.Read, aop.WithAspect(aop.Func(asp.Trace)), aop.WithPriority(10))
`
	check := func(path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("unexpected contents of %s: %s (%v)", path, got, err)
		}
	}
	writeTestFile(t, dir, "cross.go", rule)
	t.Cleanup(func() { check(filepath.Join(dir, "cross.go"), rule) })

	t.Run("selected target", func(t *testing.T) {
		out := runCmd(t, dir, bin, "aop", "usages", "-from", "./sub", "audit")
		if !strings.Contains(out, "sub.Read") {
			t.Fatal(out)
		}
		runCmdFail(t, dir, bin, "no usages", "aop", "usages", "-from", "./sub", "Trace")
		got := runCmd(t, dir, bin, "aop", "check", "--json", "./sub")
		if !strings.Contains(got, `"file":"cross.go"`) || strings.Contains(got, "example.org/policy") {
			t.Errorf("expected only the bindings on sub.Read: %s", got)
		}
	})
	t.Run("sync", func(t *testing.T) {
		runCmdFail(t, dir, bin, "stale AOP snapshot", "aop", "sync", "--check", "./...")
		runCmd(t, dir, bin, "aop", "sync", "./...")
		runCmd(t, dir, bin, "aop", "sync", "--check", "./...")
		runCmd(t, dir, bin, "aop", "sync", "--check", "./sub")
		path := filepath.Join(dir, "sub", "bind.go")
		got, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(got), "// Woven order: asp.Trace (priority=10) -> audit (priority=0)") {
			t.Fatalf("missing mixed advice chain: %s (%v)", got, err)
		}
		runCmd(t, dir, bin, "aop", "clean", "./...")
		check(path, local)
	})
	t.Run("test-only advice", func(t *testing.T) {
		writeTestFile(t, dir, "cross_test.go", `package app
import (
	"example.org/app/asp"
	"example.org/app/sub"
	"github.com/hyperf/hf/aop"
)
var _ = aop.Weave(sub.Read, aop.WithAspect(aop.Func(asp.TestOnly)))
`)
		writeTestFile(t, dir, "asp/testonly.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func TestOnly(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
		runCmd(t, dir, bin, "go", "test", "--aop-annotate", ".")
		runCmd(t, dir, bin, "aop", "sync", "--check", "./...")
	})
	t.Run("gen", func(t *testing.T) {
		out := runCmd(t, dir, bin, "aop", "gen", "--dry-run", "./sub", "Read")
		if !strings.Contains(out, "aop.Weave(Read,") {
			t.Fatal(out)
		}
	})
	t.Run("dependency", func(t *testing.T) {
		runCmd(t, dir, bin, "aop", "sync", "example.org/policy")
		check(filepath.Join(ext, "policy.go"), dep)
		runCmdFail(t, dir, bin, "expected a main-module package", "aop", "gen", "example.org/policy", "Read")
	})
	for _, root := range []string{dir, filepath.Join(dir, "sub"), ext} {
		for _, name := range []string{"zz_hf_aop_bind.go", "zz_hf_aop_rt.go"} {
			if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Errorf("unexpected virtual file %s in %s: %v", name, root, err)
			}
		}
	}
}
