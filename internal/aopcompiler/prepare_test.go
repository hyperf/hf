package aopcompiler

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRuntimeImports(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	write := func(file, src string) { t.Helper(); writeOverlayFile(t, filepath.Join(dir, file), src) }
	write("app.go", `package app
import "github.com/hyperf/hf/aop"
type Point = aop.Point
const example = "//hyperf:annotation Tag"
func unrelated(aop interface{Weave()}) {aop.Weave()}
`)
	write("enabled.go", "//go:build active\n\npackage app\n//hyperf:annotation\tTag\nfunc run() {}\n")
	write("white_test.go", `package app
import a "github.com/hyperf/hf/aop"
var _ = a.OnAnnotation[Tag](listener{})
`)
	write("black_test.go", `package app_test
import "github.com/hyperf/hf/aop"
var _ = aop.Require(aop.Weave(run,aop.WithAspect(trace{})))
`)
	check := func(flags []string, tests bool, want ...string) {
		t.Helper()
		o, err := BuildOverlay(dir, flags, []string{"."}, tests)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		if len(o.Replace) != len(want) {
			t.Fatalf("got %v, want %v", o.Replace, want)
		}
		for _, name := range want {
			path := filepath.Join(dir, name)
			pkg := "app"
			if name == externalTestRuntime {
				pkg = "app_test"
			}
			got, err := os.ReadFile(o.Replace[path])
			if err != nil || string(got) != "package "+pkg+"\nimport _ \""+RuntimePath+"\"\n" {
				t.Fatalf("%s: %q %v", name, got, err)
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("unexpected project file %s: %v", path, err)
			}
		}
	}
	tags := []string{"-tags=active"}
	check(nil, false)
	// Existing imports cover local rules, listeners and annotations, even
	// when the import and annotation are in separate source files.
	check(tags, false)
	check(nil, true)
	check(tags, true)
	write("app.go", "package app\n")
	write("white_test.go", "package app\n//hyperf:annotation Tag\nfunc white() {}\n")
	write("black_test.go", "package app_test\n//hyperf:annotation Tag\nfunc black() {}\n")
	check(tags, false, virtualRuntime)
	check(nil, true, internalTestRuntime, externalTestRuntime)
	check(tags, true, virtualRuntime, internalTestRuntime, externalTestRuntime)

	o, err := NewOverlay(dir, tags, "./enabled.go")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if !slices.Equal(o.NamedFiles, []string{virtualRuntime}) {
		t.Fatal(o.NamedFiles)
	}

	write(virtualRuntime, "package app\n")
	if o, err := NewOverlay(dir, tags, "."); err == nil || !strings.Contains(err.Error(), virtualRuntime) {
		if o != nil {
			o.Close()
		}
		t.Fatalf("expected virtual file conflict, got %v", err)
	}
}

func TestRuntimeImportsCrossPackageDeclDoesNotAddLocalRuntime(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	write := func(file, src string) { t.Helper(); writeOverlayFile(t, filepath.Join(dir, file), src) }
	write("asp/asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	write("sub/sub.go", "package sub\nfunc Run() {}\n")
	const main = `package main
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(sub.Run, aop.WithAspect(aop.Func(asp.Trace))))
func main() { sub.Run() }
`
	write("main.go", main)
	o, err := BuildOverlay(dir, nil, []string{"."}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if !o.UsesAOP || !slices.Equal(o.Targets(), []string{"sample/sub"}) {
		t.Fatalf("usesAOP=%t targets=%v", o.UsesAOP, o.Targets())
	}
	// The declaring package only holds a cross-package rule and needs no local runtime import.
	if o.Replace[filepath.Join(dir, virtualRuntime)] != "" {
		t.Fatalf("unexpected local runtime file for pure cross-package declaration: %v", o.Replace)
	}
	// The binding imports aop itself. Neither package needs a blank import.
	source, err := os.ReadFile(o.Replace[filepath.Join(dir, "sub", virtualBinding)])
	if err != nil || len(o.Replace) != 1 || !strings.Contains(string(source), `"`+RuntimePath+`"`) {
		t.Fatalf("expected a single binding importing aop: %v, %v\n%s", o.Replace, err, source)
	}

	write("child/go.mod", "module sample/child\ngo 1.26.0\n")
	write("child/main.go", main)
	for _, file := range []string{"main.go", "child/main.go"} {
		named, err := NewOverlay(dir, nil, file)
		if err != nil {
			t.Fatal(err)
		}
		defer named.Close()
		if file == "main.go" {
			if !slices.Equal(named.Targets(), o.Targets()) {
				t.Errorf("local file lost cross-package bindings: %v", named.Targets())
			}
		} else if len(named.Replace) != 0 || len(named.NamedFiles) != 0 ||
			!slices.Contains(named.DependencyPaths("sample"), "command-line-arguments") {
			t.Errorf("nested module activated bindings in parent: %+v", named)
		}
	}
}
