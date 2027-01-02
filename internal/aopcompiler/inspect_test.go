package aopcompiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func helperExport(t *testing.T, dir string) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	data := "module sample/helper\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\nreplace github.com/hyperf/hf => " + strconv.Quote(filepath.ToSlash(root)) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-export", "-f", "{{.Export}}", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func inspectFixture(t *testing.T, src string) string {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "reader.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	helperExport(t, dir)
	return dir
}

func TestInspectStandaloneTag(t *testing.T) {
	dir := inspectFixture(t, `package sample
import a "github.com/hyperf/hf/aop"
type Label struct{ Value string }
func Read() {}
var _ = a.Weave(Read, a.WithAnnotation(Label{Value: "public"}))
`)
	uses, err := InspectDir(dir, "usages", ".", "Label")
	if err != nil || !strings.Contains(uses, "sample/helper.Read") {
		t.Fatalf("tag usage: %q, %v", uses, err)
	}
	for _, command := range []string{"explain", "preview"} {
		if out, err := InspectDir(dir, command, ".", "Read"); err != nil || !strings.Contains(out, "metadata only") {
			t.Errorf("%s unexpected output for a standalone tag: %q, %v", command, out, err)
		}
	}
	if got, err := Bindings(dir, nil); err != nil || len(got) != 0 {
		t.Fatalf("a tag alone cannot add advice: %+v, %v", got, err)
	}
}

func TestBindings(t *testing.T) {
	dir := inspectFixture(t, `package sample
import (
	"context"
	a "github.com/hyperf/hf/aop"
)
type Reader struct{}
type Label struct{ Value string }
type LogMark struct{}
func log(_ context.Context, p a.Point) error { return p.Proceed() }
func trim(_ context.Context, p a.Point) error { return p.Proceed() }
func guard(_ context.Context, p a.Point) error { return p.Proceed() }
func mark(_ context.Context, p a.Point) error { _, _ = a.Annotation[Label](p); return p.Proceed() }
var _ = a.OnAnnotation[LogMark](a.Func(log), a.WithPriority(30))
var _ = a.OnAnnotation[Label](a.Func(mark), a.WithPriority(20))
//hyperf:annotation LogMark
func (*Reader) Read(context.Context) error { return nil }
func (*Reader) ReadOther(context.Context) error { return nil }
//line fictional.go:200
var _ = a.Require(a.Weave(a.Match("Reader.Read*").Exclude("Reader.ReadOther"), a.WithAspect(a.Func(guard)), a.WithPriority(50), a.WithRequireContext()))
var _ = a.Weave((*Reader).Read, a.WithAspect(a.Func(trim)), a.WithPriority(20))
var _ = a.Require(a.Weave((*Reader).Read, a.WithAnnotation(Label{Value: "protected"})))
var _ = a.Weave((*Reader).ReadOther, a.WithAnnotation(Label{Value: "normal"}))
`)
	file := filepath.Join(dir, "reader.go")
	want := []Binding{
		{"sample/helper", "Reader.Read", "guard", "around", "weave", file, 19, 50, true},
		{"sample/helper", "Reader.Read", "log", "around", "directive", file, 15, 30, false},
		{"sample/helper", "Reader.Read", "trim", "around", "weave", file, 20, 20, false},
		{"sample/helper", "Reader.Read", "mark", "around", "annotation", file, 21, 20, true},
		{"sample/helper", "Reader.ReadOther", "mark", "around", "annotation", file, 22, 20, false},
	}
	got, err := Bindings(dir, []string{"-mod=readonly"}, ".")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("resolved advice in execution order: %+v, %v", got, err)
	}
}

func TestBindingsRejectInvalid(t *testing.T) {
	dir := inspectFixture(t, `package sample
import (
	"context"
	a "github.com/hyperf/hf/aop"
)
func trim(_ context.Context, p a.Point) error { return p.Proceed() }
func Run() {}
var _ = a.Weave(Run, a.WithAspect(a.Func(trim), a.Func(trim)))
`)
	got, err := Bindings(dir, nil)
	if err == nil || !strings.Contains(err.Error(), "duplicate aspect") || len(got) != 0 {
		t.Fatalf("expected plan error, got %+v, %v", got, err)
	}

	// Build validation must retain the original directory of a staged module.
	o, err := NewOverlay(dir, nil, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	o.original["sample/helper"] = filepath.Join(dir, "original")
	flags, err := o.Flags(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Check(dir, flags, "."); err == nil || !strings.Contains(filepath.ToSlash(err.Error()), "original/reader.go:") {
		t.Fatalf("expected error at original source: %v", err)
	}
}

func TestBindingCgoPosition(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	cache := t.TempDir()
	original := filepath.Join(dir, "bridge.go")
	if err := os.WriteFile(original, []byte("package bridge\nimport (\n\t\"context\"\n\t_ \"github.com/hyperf/hf/aop\"\n)\nvar _ context.Context\n"), 0600); err != nil {
		t.Fatal(err)
	}
	helperExport(t, dir)
	deps, err := listPackages(dir, nil, ".")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a cmd/cgo input to go list -compiled without requiring a C compiler.
	for _, tc := range []struct {
		name, origin string
		ok           bool
	}{
		{"original", original, true},
		{"unlisted", filepath.Join(dir, "ignored.go"), false},
		{"other-package", filepath.Join(cache, "bridge.go"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkgs := slices.Clone(deps)
			compiled := filepath.Join(cache, "build-d")
			for i := range pkgs {
				if pkgs[i].Dir == dir {
					pkgs[i].GoFiles = nil
					pkgs[i].CgoFiles = []string{"bridge.go"}
					pkgs[i].CompiledGoFiles = []string{compiled}
				}
			}
			generated := "// Code generated by cmd/cgo; DO NOT EDIT.\n\n//line " + tc.origin + ":1:1\n" +
				"package bridge\n\nimport (\n\t\"context\"\n\ta \"github.com/hyperf/hf/aop\"\n)\nfunc log(_ context.Context, p a.Point) error { return p.Proceed() }\nfunc Read() {}\nvar _ = a.Weave(Read, a.WithAspect(a.Func(log)))\n"
			if err := os.WriteFile(compiled, []byte(generated), 0600); err != nil {
				t.Fatal(err)
			}
			plans, err := plansFor(dir, nil, pkgs)
			if err != nil || len(plans) != 1 {
				t.Fatalf("plans: %d, %v", len(plans), err)
			}
			p := plans[0]
			pos, err := p.bindingPosition(p.targets[0].hooks[0].pos)
			if tc.ok {
				if err != nil || pos.Filename != original || pos.Line != 9 {
					t.Fatalf("expected bridge.go:9, got %v, %v", pos, err)
				}
			} else if err == nil || strings.Contains(err.Error(), cache) {
				t.Fatalf("expected unmappable binding without a cache path, got %v, %v", pos, err)
			}
		})
	}
}
