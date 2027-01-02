package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPCrossBindingLocations(t *testing.T) {
	repo, hf := buildAOPCLI(t, "hf")
	project := func() string {
		t.Helper()
		app := t.TempDir()
		for _, pkg := range []string{"probe", "svc", "cmd"} {
			if err := os.Mkdir(filepath.Join(app, pkg), 0755); err != nil {
				t.Fatal(err)
			}
		}
		writeTestFile(t, app, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
`, filepath.ToSlash(repo)))
		writeTestFile(t, app, "svc/service.go", "package svc\nfunc Run() int { return 1 }\n")
		writeTestFile(t, app, "probe/probe.go", `package probe
import ("context"; a "github.com/hyperf/hf/aop")
type Note struct { X int }
func Trace(_ context.Context, p a.Point) error {
 n, _ := a.Annotation[Note](p)
 a.SetValue(p, n.X)
 return nil
}
`)
		writeTestFile(t, app, "app.go", `package app
import ("example.org/app/probe"; "example.org/app/svc"; a "github.com/hyperf/hf/aop")
var _ = a.Require(a.Weave(svc.Run, a.WithAspect(a.Func(probe.Trace)),
 a.WithAnnotation(func() probe.Note {
  return probe.Note{X: 42}
 })))
func Value() int { return svc.Run() }
`)
		writeTestFile(t, app, "app_test.go", `package app
import "testing"
func TestValue(t *testing.T) { if n:=Value(); n!=42 { t.Fatal(n) } }
`)
		writeTestFile(t, app, "cmd/main.go", `package main
import "example.org/app"
func main(){ println(app.Value()) }
`)
		return app
	}
	t.Run("coverage", func(t *testing.T) {
		app := project()
		for _, file := range []string{"service.go", "app.go"} {
			if file == "app.go" {
				if err := os.Rename(filepath.Join(app, "svc", "service.go"), filepath.Join(app, "svc", file)); err != nil {
					t.Fatal(err)
				}
			}
			runCmd(t, app, hf, "go", "test", "-count=1", "-coverpkg=./...", "-coverprofile=cover.out", ".")
			runCmd(t, app, "go", "tool", "cover", "-func=cover.out")
			runCmd(t, app, "go", "tool", "cover", "-html=cover.out", "-o", "cover.html")
			data, err := os.ReadFile(filepath.Join(app, "cover.out"))
			if err != nil {
				t.Fatal(err)
			}
			profile := string(data)
			// Go 1.26 starts at the opening brace, 1.27 at the first statement.
			provider := false
			for line := range strings.Lines(profile) {
				if strings.HasPrefix(line, "example.org/app/app.go:4.") || strings.HasPrefix(line, "example.org/app/app.go:5.") {
					provider = strings.HasSuffix(line, " 1 1\n")
				}
			}
			if !provider || strings.Count(profile, "example.org/app/app.go:") != 2 ||
				strings.Count(profile, "example.org/app/svc/") != 1 || !strings.Contains(profile, "example.org/app/svc/"+file+":2.") {
				t.Fatalf("expected provider coverage exactly once in the original file:\n%s", profile)
			}
		}
	})
	t.Run("multiple rules and output directory", func(t *testing.T) {
		app := project()
		if err := os.Mkdir(filepath.Join(app, "reports"), 0755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, app, "svc/service.go", "package svc\nfunc Run() int { return 1 }\nfunc Skip() int {return 2}\n")
		writeTestFile(t, app, "app.go", `package app
import ("example.org/app/probe"; "example.org/app/svc"; a "github.com/hyperf/hf/aop")
var _ = a.Require(
 a.Weave(svc.Run,a.WithAspect(a.Func(probe.Trace)),a.WithAnnotation(func()probe.Note{return probe.Note{X:42}})),
 a.Weave(svc.Skip,a.WithAspect(a.Func(probe.Trace)),a.WithAnnotation(func()probe.Note{return probe.Note{X:90}})),
)
func Value() int{return svc.Run()}
`)
		report := filepath.Join(app, "reports", "data=1.out")
		args := []string{"go", "test", "-C", app, "-count=2", "-covermode=atomic", "-coverpkg=./...", "-outputdir", "reports", "-coverprofile", "data=1.out", "."}
		runCmd(t, repo, hf, args...)
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		// Both rules need an original source block, including the uncalled one.
		var called, skipped bool
		for line := range strings.SplitSeq(string(data), "\n") {
			switch {
			case strings.HasPrefix(line, "example.org/app/app.go:4."):
				called = strings.HasSuffix(line, " 1 2")
			case strings.HasPrefix(line, "example.org/app/app.go:5."):
				skipped = strings.HasSuffix(line, " 1 0")
			}
		}
		if !called || !skipped || !bytes.HasPrefix(data, []byte("mode: atomic\n")) ||
			bytes.Count(data, []byte("example.org/app/app.go:")) != 3 || bytes.Contains(data, []byte(".hf-aop")) {
			t.Fatalf("profile: %s", data)
		}
		runCmd(t, app, "go", "tool", "cover", "-func="+report)
		writeTestFile(t, app, "app_test.go", `package app
import "testing"
func TestValue(t *testing.T) { t.Fatal("deliberate failure") }
`)
		runCmdFail(t, repo, hf, "deliberate failure", args...)
		if got, err := os.ReadFile(report); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("failed test replaced previous profile: %v\n%s", err, got)
		}
	})
	t.Run("trimpath", func(t *testing.T) {
		build := func(dir string) []byte {
			t.Helper()
			exe := filepath.Join(t.TempDir(), "app.exe")
			runCmd(t, dir, hf, "go", "build", "-trimpath", "-o", exe, "./cmd")
			if got := strings.TrimSpace(runCmd(t, dir, exe)); got != "42" {
				t.Fatal(got)
			}
			data, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		first, second := project(), project()
		if !bytes.Equal(build(first), build(second)) {
			t.Fatal("woven -trimpath build depends on checkout path")
		}
		explain := runCmd(t, second, hf, "aop", "explain", "-from", ".", "./svc", "Run")
		if !strings.Contains(explain, "app.go:3") || strings.Contains(explain, "hf-aop-overlay-") {
			t.Fatal(explain)
		}
		writeTestFile(t, second, "svc/service.go", "package svc\nfunc Run() string { return \"plain\" }\n")
		runCmdFail(t, second, hf, "app.go:3", "go", "build", "-trimpath", "-o", filepath.Join(second, "invalid"), "./cmd")
	})
}
