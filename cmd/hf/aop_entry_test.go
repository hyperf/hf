package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPEntryScope(t *testing.T) {
	root, hf := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, dir, name, src)
	}
	write("go.mod", fmt.Sprintf("module sample\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\nreplace github.com/hyperf/hf => %q\n", filepath.ToSlash(root)))
	write("sub/sub.go", "package sub\nfunc Name() string { return \"plain\" }\n")
	write("asp/asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Wrap(_ context.Context, p aop.Point) error { aop.SetValue(p, "woven"); return nil }
`)
	const binding = `import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(sub.Name, aop.WithAspect(aop.Func(asp.Wrap))))
`
	write("policy/policy.go", "package policy\n"+binding)
	const plain = "package main\nimport \"sample/sub\"\nfunc main() { println(sub.Name()) }\n"
	const woven = "package main\nimport (_ \"sample/policy\"; \"sample/sub\")\nfunc main() { println(sub.Name()) }\n"
	write("cmd1/main.go", woven)
	write("cmd2/main.go", plain)
	write("cmd3/main.go", woven)
	t.Run("entry and target checks", func(t *testing.T) {
		for _, pattern := range []string{"./cmd1", "./cmd2", "./sub", "./..."} {
			out := runCmd(t, dir, hf, "aop", "check", "--strict", "--json", pattern)
			var report aopCheckReport
			if err := json.Unmarshal([]byte(out), &report); err != nil || !report.OK || !report.CompileChecked {
				t.Fatalf("%s: %v: %s", pattern, err, out)
			}
			if pattern == "./cmd2" {
				if len(report.Compile) != 0 {
					t.Errorf("unreachable declaration in %s: %s", pattern, out)
				}
			} else if len(report.Compile) != 1 || report.Compile[0].File != "policy/policy.go" || !report.Compile[0].Required {
				t.Errorf("missing declaration in %s: %s", pattern, out)
			}
		}
	})
	const conflict = "run separately"
	t.Run("build", func(t *testing.T) {
		runCmdFail(t, dir, hf, conflict, "go", "build", "./cmd1", "./cmd2")
		runCmdFail(t, dir, hf, conflict, "go", "build", "./...")
		out := t.TempDir()
		runCmd(t, dir, hf, "go", "build", "-o", out, "./cmd1", "./cmd3", "./sub")
		if got := strings.TrimSpace(runCmd(t, dir, filepath.Join(out, "cmd3"))); got != "woven" {
			t.Fatalf("lost common policy: %q", got)
		}
		// A library listed alongside the executable isn't necessarily imported.
		runCmd(t, dir, hf, "go", "build", "-o", out, "./cmd2", "./policy")
		if got := strings.TrimSpace(runCmd(t, dir, filepath.Join(out, "cmd2"))); got != "plain" {
			t.Fatalf("unlinked library policy applied to cmd2: %q", got)
		}
	})
	t.Run("test", func(t *testing.T) {
		write("one/one_test.go", `package one_test
import "testing"
`+binding+`func TestOne(t *testing.T) { if got := sub.Name(); got != "woven" { t.Fatal(got) } }
`)
		write("two/two_test.go", `package two
import ("sample/sub"; "testing")
func TestTwo(t *testing.T) { if got := sub.Name(); got != "plain" { t.Fatal(got) } }
`)
		runCmdFail(t, dir, hf, conflict, "test", "-count=1", "./one", "./two")
		runCmd(t, dir, hf, "test", "-count=1", "./one")
		runCmd(t, dir, hf, "test", "-count=1", "./two")

		// An external test can bind its own package's test variant without
		// affecting the ordinary package linked into another test binary.
		write("one/one.go", "package one\nfunc Name() string { return \"plain\" }\n")
		write("one/one_test.go", `package one_test
import "testing"
`+strings.ReplaceAll(binding, "sub", "one")+`func TestOne(t *testing.T) { if got := one.Name(); got != "woven" { t.Fatal(got) } }
`)
		write("two/two_test.go", `package two
import ("sample/one"; "sample/sub"; "testing")
func TestTwo(t *testing.T) {
	if one.Name() != "plain" || sub.Name() != "plain" { t.Fatal(one.Name(), sub.Name()) }
}
`)
		runCmd(t, dir, hf, "test", "-count=1", "./...")
	})
	t.Run("reachable local dependency", func(t *testing.T) {
		write("sub/bind.go", `package sub
import ("sample/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(Name, aop.WithAspect(aop.Func(asp.Wrap)))
`)
		runCmdFail(t, dir, hf, "optional_binding", "aop", "check", "--strict", "./cmd2")
	})
}
