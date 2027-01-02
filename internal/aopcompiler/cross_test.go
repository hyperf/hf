package aopcompiler

import (
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCrossPackageWeaveFeatures(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)

	// Independent aspects and annotations package (no dependency on target packages).
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import (
	"context"
	"github.com/hyperf/hf/aop"
)

var CtorCalls int

type Prefix struct {
	Tag string
}

func NewPrefix(tag string) Prefix {
	CtorCalls++
	return Prefix{Tag: tag}
}

func (pr Prefix) Process(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if v, ok := aop.Result[string](p); ok {
		aop.SetValue(p, pr.Tag+":"+v)
	}
	return nil
}

func Upper(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if v, ok := aop.Result[string](p); ok {
		aop.SetValue(p, "["+v+"]")
	}
	return nil
}

type Note struct {
	Label string
}

func NoteWrap(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if n, ok := aop.Annotation[Note](p); ok {
		if v, ok := aop.Result[string](p); ok {
			aop.SetValue(p, n.Label+"="+v)
		}
	}
	return nil
}

var _ = aop.OnAnnotation[Note](aop.Func(NoteWrap))
`)

	// Target package with exported/unexported functions, methods and generics.
	writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc

type Repo struct{}

func (r *Repo) Get(k string) string    { return secret(k) }
func (r *Repo) Delete(k string) string { return "del:" + k }
func (r *Repo) Ping() string           { return "pong" }
func secret(k string) string           { return k }
func Echo[T any](v T) T                { return v }
`)

	// Second package verifying cross-package rules merge deterministically across files.
	writeOverlayFile(t, filepath.Join(dir, "cmd/api/bind_a.go"), `package main
import (
	myasp "sample/asp"
	"sample/svc"
	"github.com/hyperf/hf/aop"
)

const (
	svcPkg   = "sample/" + "svc"
	highPrio = 100
	tagName  = "api"
)

var _ = aop.Require(
	// Exact method + local const priority + aliased import constructor (must run once!)
	aop.Weave((*svc.Repo).Get, aop.WithAspect(myasp.NewPrefix(tagName)), aop.WithPriority(highPrio)),
	// Match().In().Exclude() order
	aop.Weave(aop.Match("Repo.*").In(svcPkg).Exclude("Repo.Ping", "Repo.Get"), aop.WithAspect(aop.Func(myasp.Upper))),
	// Match().Exclude().In() reverse order + unexported function target
	aop.Weave(aop.Match("sec*", "Echo").Exclude("Echo").In(svcPkg), aop.WithAnnotation(myasp.Note{Label: "sec"})),
	// Exact generic function instance
	aop.Weave(svc.Echo[string], aop.WithAspect(aop.Func(myasp.Upper))),
)
`)
	writeOverlayFile(t, filepath.Join(dir, "cmd/api/main.go"), `package main
import (
	"fmt"
	"sample/asp"
	"sample/svc"
)
func localFn() string { return "local" }
func main() {
	r := &svc.Repo{}
	fmt.Printf("%s|%s|%s|%s|%d\n", r.Get("k"), r.Delete("x"), r.Ping(), svc.Echo("hi"), asp.CtorCalls)
}
`)
	// Unrelated second command that does NOT import cmd/api must not receive cmd/api's rules.
	writeOverlayFile(t, filepath.Join(dir, "cmd/worker/main.go"), `package main
import (
	"fmt"
	"sample/svc"
)
func main() {
	r := &svc.Repo{}
	fmt.Printf("%s|%s|%s\n", r.Get("k"), r.Delete("x"), r.Ping())
}
`)

	// Verify InspectFrom discovers bindings from -from ./cmd/api and isolates ./cmd/worker.
	explained, err := InspectFrom(dir, "explain", "./cmd/api", "./svc", "Repo.Get")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(explained, "asp.Prefix") || !strings.Contains(filepath.ToSlash(explained), "cmd/api/bind_a.go:16") {
		t.Fatalf("unexpected explain output:\n%s", explained)
	}
	if _, err := InspectFrom(dir, "explain", "./cmd/worker", "./svc", "Repo.Get"); err == nil {
		t.Fatal("expected cmd/worker to have no woven target for svc.Repo.Get")
	}

	// Build and run with a real hf binary to verify runtime behavior and single constructor evaluation.
	hf := filepath.Join(t.TempDir(), "hf.exe")
	buildHF := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
	buildHF.Dir = filepath.Join("..", "..")
	if out, err := buildHF.CombinedOutput(); err != nil {
		t.Fatalf("build hf: %v\n%s", err, out)
	}
	runHF := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), hf, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hf %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// api gets all 4 cross-package rules; CtorCalls must be exactly 1 (never executed twice in cmd/api!).
	if got := runHF("go", "run", "./cmd/api"); got != "api:sec=k|[del:x]|pong|[hi]|1" {
		t.Fatalf("cmd/api got %q, want %q", got, "api:sec=k|[del:x]|pong|[hi]|1")
	}
	// worker does not import cmd/api so svc stays completely unwoven!
	if got := runHF("go", "run", "./cmd/worker"); got != "k|del:x|pong" {
		t.Fatalf("cmd/worker got %q, want %q", got, "k|del:x|pong")
	}

	// Go 1.27 cross-package generic method exact instance weaving.
	if version.Compare(runtime.Version(), "go1.27") >= 0 {
		writeOverlayFile(t, filepath.Join(dir, "gbox/gbox.go"), `//go:build go1.27

package gbox

type Box[K comparable] struct{ Key K }

func (b *Box[K]) LoadAs[V any](v V) V { return v }
`)
		writeOverlayFile(t, filepath.Join(dir, "cmd/gen127/main.go"), `//go:build go1.27

package main
import (
	"fmt"
	"sample/asp"
	"sample/gbox"
	"github.com/hyperf/hf/aop"
)
var _ = aop.Require(aop.Weave((*gbox.Box[int]).LoadAs[string], aop.WithAspect(aop.Func(asp.Upper))))
func main() {
	b := &gbox.Box[int]{Key: 1}
	fmt.Printf("%s|%d\n", b.LoadAs("ok"), b.LoadAs(7))
}
`)
		o127, err := NewOverlay(dir, nil, "./cmd/gen127")
		if err != nil {
			t.Fatal(err)
		}
		bindSrc, err := os.ReadFile(o127.Replace[filepath.Join(dir, "gbox", virtualBinding)])
		o127.Close()
		if err != nil || !strings.Contains(string(bindSrc), "//go:build go1.27\n") {
			t.Fatalf("expected //go:build go1.27 for generic method binding, got %v:\n%s", err, bindSrc)
		}
		if got := runHF("go", "run", "./cmd/gen127"); got != "[ok]|7" {
			t.Fatalf("go1.27 cross generic method got %q, want [ok]|7", got)
		}
	}
}

func TestCrossPackageTestOnlyScope(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)

	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Wrap(_ context.Context, p aop.Point) error {
	aop.SetValue(p, "woven-in-test")
	return nil
}
`)
	writeOverlayFile(t, filepath.Join(dir, "sub/sub.go"), `package sub
func Name() string { return "plain" }
`)
	// These test binaries bind distinct dependencies and can share an overlay.
	writeOverlayFile(t, filepath.Join(dir, "repo/repo.go"), `package repo
type Repo struct{}
func (*Repo) Get() string { return "plain" }
`)
	writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("fmt"; "sample/sub")
func main() { fmt.Println(sub.Name()) }
`)
	writeOverlayFile(t, filepath.Join(dir, "main_ext_test.go"), `package main_test
import (
	"testing"
	"sample/asp"
	"sample/sub"
	"github.com/hyperf/hf/aop"
)
var _ = aop.Require(aop.Weave(sub.Name, aop.WithAspect(aop.Func(asp.Wrap))))
func TestCrossFromExternalTest(t *testing.T) {
	if got := sub.Name(); got != "woven-in-test" {
		t.Fatalf("sub.Name() = %q, want woven-in-test", got)
	}
}
`)
	// External tests see the package's internal-test exports.
	writeOverlayFile(t, filepath.Join(dir, "variant/variant.go"), "package variant\n")
	writeOverlayFile(t, filepath.Join(dir, "variant/export_test.go"), `package variant
import "sample/repo"
type Repo = repo.Repo
func Extra() string { return "only in tests" }
`)
	writeOverlayFile(t, filepath.Join(dir, "variant/variant_test.go"), `package variant_test
import ("testing"; "sample/asp"; "sample/variant"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave((*variant.Repo).Get, aop.WithAspect(aop.Func(asp.Wrap))))
var _ = aop.Require(aop.Weave(variant.Extra, aop.WithAspect(aop.Func(asp.Wrap))))
func TestVariant(t *testing.T) {
	if got := new(variant.Repo).Get(); got != "woven-in-test" {
		t.Fatalf("variant.Repo.Get() = %q, want woven-in-test", got)
	}
	if got := variant.Extra(); got != "woven-in-test" {
		t.Fatalf("variant.Extra() = %q, want woven-in-test", got)
	}
}
`)

	hf := filepath.Join(t.TempDir(), "hf.exe")
	buildHF := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
	buildHF.Dir = filepath.Join("..", "..")
	if out, err := buildHF.CombinedOutput(); err != nil {
		t.Fatalf("build hf: %v\n%s", err, out)
	}
	// Production run must NOT pick up the test-only cross-package rule.
	prod := exec.CommandContext(t.Context(), hf, "go", "run", ".")
	prod.Dir = dir
	out, err := prod.CombinedOutput()
	if err != nil {
		t.Fatalf("hf go run: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "plain" {
		t.Fatalf("prod got %q, want plain", out)
	}
	// hf test MUST apply the external-test cross-package rule.
	tst := exec.CommandContext(t.Context(), hf, "test", "-count=1", ".", "./variant")
	tst.Dir = dir
	if out, err := tst.CombinedOutput(); err != nil {
		t.Fatalf("hf test: %v\n%s", err, out)
	}
}

func TestCrossPackageDiagnostics(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	newDir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "sub/sub.go"), `package sub
func Run() {}
`)
		return dir
	}

	t.Run("package-local var rejected", func(t *testing.T) {
		dir := newDir(t)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/sub"; "github.com/hyperf/hf/aop")
type localAsp struct{}
func (localAsp) Process(ctx any, p aop.Point) error { return nil }
var localVal = localAsp{}
var _ = aop.Weave(sub.Run, aop.WithAspect(localVal))
`)
		_, err := NewOverlay(dir, nil, ".")
		if err == nil || !strings.Contains(err.Error(), "cannot reference package-local symbol") || !strings.Contains(err.Error(), "main.go:6") {
			t.Fatalf("expected package-local error with line, got %v", err)
		}
	})

	t.Run("import cycle detected early", func(t *testing.T) {
		dir := newDir(t)
		writeOverlayFile(t, filepath.Join(dir, "cyclic/cyclic.go"), `package cyclic
import ("context"; "sample/sub"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { sub.Run(); return p.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/cyclic"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Run, aop.WithAspect(aop.Func(cyclic.Trace)))
`)
		_, err := NewOverlay(dir, nil, ".")
		if err == nil || !strings.Contains(err.Error(), "import cycle") || !strings.Contains(err.Error(), "sample/cyclic") {
			t.Fatalf("expected import cycle diagnostic, got %v", err)
		}
	})

	t.Run("unknown target package fails fast", func(t *testing.T) {
		dir := newDir(t)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(aop.Match("Run").In("sample/notimported"), aop.WithAspect(aop.Func(asp.Trace)))
`)
		_, err := NewOverlay(dir, nil, ".")
		if err == nil || !strings.Contains(err.Error(), "not in the current build") {
			t.Fatalf("expected missing target error, got %v", err)
		}
	})

	t.Run("duplicate In rejected", func(t *testing.T) {
		dir := newDir(t)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = sub.Run
var _ = aop.Weave(aop.Match("Run").In("sample/sub").In("sample/sub"), aop.WithAspect(aop.Func(asp.Trace)))
`)
		_, err := NewOverlay(dir, nil, ".")
		if err == nil || !strings.Contains(err.Error(), "at most one In") {
			t.Fatalf("expected duplicate In error, got %v", err)
		}
	})

	t.Run("non-constant In rejected", func(t *testing.T) {
		dir := newDir(t)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var pkg = "sample/sub"
var _ = sub.Run
var _ = aop.Weave(aop.Match("Run").In(pkg), aop.WithAspect(aop.Func(asp.Trace)))
`)
		_, err := NewOverlay(dir, nil, ".")
		if err == nil || !strings.Contains(err.Error(), "constant string package path") {
			t.Fatalf("expected constant In error, got %v", err)
		}
	})

	t.Run("dependency cross-package rule ignored", func(t *testing.T) {
		dir := newDir(t)
		// Create a foreign dependency module that attempts to weave sample/sub.
		depDir := filepath.Join(dir, "dep")
		writeOverlayFile(t, filepath.Join(depDir, "go.mod"), "module example.org/dep\ngo 1.26.0\n")
		writeOverlayFile(t, filepath.Join(depDir, "dep.go"), `package dep
import "github.com/hyperf/hf/aop"
var _ = aop.Weave(aop.Match("Run").In("sample/sub"), aop.WithAspect(nil))
func Touch() {}
`)
		modPath := filepath.Join(dir, "go.mod")
		raw, err := os.ReadFile(modPath)
		if err != nil {
			t.Fatal(err)
		}
		writeOverlayFile(t, modPath, string(raw)+"require example.org/dep v0.0.0\nreplace example.org/dep => ./dep\n")
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("example.org/dep"; "sample/sub")
func main() { dep.Touch(); sub.Run() }
`)
		o, err := NewOverlay(dir, nil, ".")
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		if len(o.Targets()) != 0 {
			t.Fatalf("dependency cross-package rule should be ignored, got targets %v", o.Targets())
		}
	})
}

func TestCrossPackageTestShadow(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "service.go"), "package sample\n")
	writeOverlayFile(t, filepath.Join(dir, "export_test.go"), `package sample
func Extra() {}
func len(string) int { return 99 }
`)
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
type Policy struct{ N int }
func (Policy) Process(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(dir, "service_test.go"), `package sample_test
import ("sample"; "sample/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sample.Extra, aop.WithAspect(asp.Policy{N: len("x")}))
`)
	o, err := BuildOverlay(dir, nil, []string{"."}, true)
	if o != nil {
		o.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "shadows predeclared len") {
		t.Fatalf("expected test-local len to be rejected: %v", err)
	}
}

func TestCrossPackageResolution(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	write := func(name, data string) { writeOverlayFile(t, filepath.Join(dir, name), data) }
	write("svc/svc.go", `package svc
type Repo struct{}
func (*Repo) Get() {}
type Box[T any] struct{}
func (*Box[T]) Get() {}
type Key int
type Token = int
type uint16 int
func Echo[T any](v T) T { return v }
func Run() {}
var Label = "right"
const Path = "sample/svc"
var hf_aop, hf_ext0 int
`)
	write("facade/facade.go", `package facade
import "sample/svc"
type Repo = svc.Repo
const Path = svc.Path
`)
	write("asp/asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
type Labels map[string]any
type Wrap struct { Labels Labels }
func (Wrap) Process(context.Context, aop.Point) error {return nil}
`)
	for _, tc := range []struct{ name, src string }{
		{"alias", `import "sample/svc"
type R = svc.Repo
var _ = Require(Weave((*R).Get, WithAspect(asp.Wrap{})))`},
		{"pointer alias", `import "sample/svc"
type Ptr = *svc.Repo
var _ = Require(Weave(Ptr.Get, WithAspect(asp.Wrap{})))`},
		{"generic alias", `import "sample/svc"
type Alias[T any] = svc.Box[T]
var _ = Require(Weave((*Alias[int]).Get, WithAspect(asp.Wrap{})))`},
		{"receiver alias argument", `import "sample/svc"
type K = int
var _ = Require(Weave((*svc.Box[K]).Get, WithAspect(asp.Wrap{})))`},
		{"generic alias argument", `import "sample/svc"
type Alias[T any] = svc.Box[T]
var _ = Require(Weave(svc.Echo[Alias[int]], WithAspect(asp.Wrap{})))`},
		{"generic alias multiple arguments", `import "sample/svc"
type Pair[K, V any] = svc.Box[struct{ Key K; Value V }]
var _ = Require(Weave(svc.Echo[Pair[int,string]], WithAspect(asp.Wrap{})))`},
		{"reexported alias", `import "sample/facade"
var _ = Require(Weave((*facade.Repo).Get, WithAspect(asp.Wrap{})))`},
		{"reexported path", `import "sample/facade"
var _ = Require(Weave(Match("Run").In(facade.Path), WithAspect(asp.Wrap{})))`},
		{"dot", `import . "sample/svc"
var _ = Require(Weave[func()](Run, WithAspect(asp.Wrap{})))`},
		{"constants", `import "sample/svc"
const len = "key"
const f float32 = 1.25
const r = 'x'
const big = 1e100
var _ = Require(Weave(Match("Run").In(svc.Path), WithAspect(asp.Wrap{Labels: asp.Labels{len:f,"r":r,"big":big}})))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("main.go", "package main\nimport (. \"github.com/hyperf/hf/aop\"; \"sample/asp\")\n"+tc.src+"\nfunc main(){}")
			o, err := NewOverlay(dir, nil, ".")
			if err != nil {
				t.Fatal(err)
			}
			defer o.Close()
			if len(o.Targets()) != 1 || o.Targets()[0] != "sample/svc" {
				t.Fatalf("required binding missing: %v", o.Targets())
			}
			flags, err := o.Flags(nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := listPackages(dir, flags, "."); err != nil {
				t.Fatal(err)
			}
		})
	}

	// Moving the binding must never change the selected instance or capture
	// a different value, even when the resulting Go code would compile.
	for _, tc := range []struct{ name, expr, want string }{
		{"bad kind", `Match("Run").In(1), WithAspect(asp.Wrap{})`, "constant string"},
		{"shadow", `svc.Run, WithAspect(asp.Wrap{Labels: asp.Labels{"v": func() string {
	Label := "wrong"; _ = Label; return svc.Label
}()}})`, "shadow"},
		{"builtin", `svc.Echo[uint16], WithAspect(asp.Wrap{})`, "shadow"},
		{"shadow alias", `svc.Run, WithAspect(asp.Wrap{Labels: asp.Labels{"v": func() int {
	Key := func(i int) int { return i+10 }; _ = Key; return int(K(1))
}()}})`, "shadow"},
		{"shadow nested alias", `svc.Run, WithAspect(asp.Wrap{Labels: asp.Labels{"v": func() int {
	type Token = uint8; return int(Tokens{1}[0]-2)
}()}})`, "shadow"},
		{"shadow bool", `svc.Run, WithAspect(asp.Wrap{Labels: asp.Labels{"v": func() bool {
	true := false; _ = true; return Enabled
}()}})`, "shadow"},
		{"anonymous", `svc.Echo[struct{x int}], WithAspect(asp.Wrap{})`, "unexported"},
		{"wrong type", `svc.Run, WithAspect(asp.Wrap{Labels: asp.Labels{"v": func() any {
	type uint8 int; return Tag
}()}})`, "shadow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("main.go", `package main
import (. "github.com/hyperf/hf/aop"; "sample/asp"; "sample/svc")
const Tag uint8 = 4
const Enabled = true
type K = svc.Key
type Tokens = []svc.Token
var _ = Require(Weave(`+tc.expr+`))
func main() { svc.Run() }
`)
			o, err := NewOverlay(dir, nil, ".")
			if err == nil {
				o.Close()
				t.Fatalf("expected %q diagnostic", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "main.go:") {
				t.Fatalf("expected %q at declaration, got %v", tc.want, err)
			}
		})
	}
}

func TestCompileExternalTrimPathSymlink(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real")
	if err := os.MkdirAll(realRoot, 0755); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(base, "link")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skip(err)
	}
	var gotTrim string
	err := CompileExternal(
		RuntimePath+"/aoptest", // short-circuits inside compilePackage after trimpath rewrite
		"example.org/app",
		linkRoot,
		[]string{"-trimpath", "/dep=>example.org/dep"},
		func(updated []string) error {
			gotTrim = compilerFlag(updated, "-trimpath")
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	phys := physicalDir(linkRoot)
	if !strings.Contains(gotTrim, linkRoot+"=>example.org/app") || !strings.Contains(gotTrim, phys+"=>example.org/app") {
		t.Fatalf("expected both symlink and physical root in -trimpath, got %q", gotTrim)
	}
}

func TestCrossPackagePolishEdgeCases(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	t.Run("alias conversion, unsafe.Pointer, untyped float/complex, non-aop Require", func(t *testing.T) {
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "fmt"; "github.com/hyperf/hf/aop")
type Note struct { Label string }
func MakeNote() Note { return Note{Label: "n"} }
type Wrap struct {
	P *int
	X any
}
func (w Wrap) Process(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if _, ok := aop.Result[string](p); ok {
		aop.SetValue(p, fmt.Sprintf("%T:%v", w.X, w.X))
	}
	return nil
}
type Pass struct{ X any }
func (Pass) Process(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc
type Pointer struct{} // must NOT false-positive shadow unsafe.Pointer!
func Run() string { return "plain" }
func Echo[T any](v T) T { return v }
`)
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import (
	"fmt"
	"unsafe"
	"sample/asp"
	"sample/svc"
	"github.com/hyperf/hf/aop"
)
type Ptr = *int
type Fn = func() asp.Note
const z = 1 + 0i
const f = real(1 + 0i)

// Non-aop Require with closure/call argument must not trigger "cannot resolve AOP binding".
func Require(any) int { return 0 }
func makeFn() func(any) int { return func(any) int { return 0 } }
var _ = Require(makeFn()(fmt.Sprint))

var _ = aop.Require(
	aop.Weave(svc.Run, aop.WithAspect(asp.Wrap{P: Ptr(nil), X: z}), aop.WithAnnotation(Fn(asp.MakeNote))),
	aop.Weave(svc.Echo[unsafe.Pointer], aop.WithAspect(asp.Pass{X: f})),
)
func main() {
	var x int
	_ = svc.Echo(unsafe.Pointer(&x))
	fmt.Println(svc.Run())
}
`)
		o, err := NewOverlay(dir, nil, ".")
		if err != nil {
			t.Fatal(err)
		}
		bindSrc, err := os.ReadFile(o.Replace[filepath.Join(dir, "svc", virtualBinding)])
		o.Close()
		if err != nil {
			t.Fatal(err)
		}
		src := string(bindSrc)
		if !strings.Contains(src, "(*int)(nil)") || !strings.Contains(src, "(func() ") {
			t.Fatalf("expected parenthesized alias conversions in:\n%s", src)
		}
		hf := filepath.Join(t.TempDir(), "hf.exe")
		buildHF := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
		buildHF.Dir = filepath.Join("..", "..")
		if out, err := buildHF.CombinedOutput(); err != nil {
			t.Fatalf("build hf: %v\n%s", err, out)
		}
		cmd := exec.CommandContext(t.Context(), hf, "go", "run", ".")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hf go run: %v\n%s", err, out)
		}
		if got := strings.TrimSpace(string(out)); got != "complex128:(1+0i)" {
			t.Fatalf("got %q, want complex128:(1+0i)", got)
		}
	})

	t.Run("universe alias shadow detected", func(t *testing.T) {
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
type Wrap struct{}
func (Wrap) Process(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc
type error int
type any int
type byte int
func Echo[T interface{}](v T) T { return v }
`)
		for _, tc := range []struct{ alias, want string }{
			{"type E = error; var _ = aop.Weave(svc.Echo[E], aop.WithAspect(asp.Wrap{}))", "shadow"},
			{"var _ = aop.Weave(svc.Echo[any], aop.WithAspect(asp.Wrap{}))", "shadow"},
			{"type S = []any; var _ = aop.Weave(svc.Echo[S], aop.WithAspect(asp.Wrap{}))", "shadow"},
			{"type B = []byte; var _ = aop.Weave(svc.Echo[B], aop.WithAspect(asp.Wrap{}))", "shadow"},
		} {
			writeOverlayFile(t, filepath.Join(dir, "main.go"), "package main\nimport (\"sample/asp\"; \"sample/svc\"; \"github.com/hyperf/hf/aop\")\n"+tc.alias+"\n")
			o, err := NewOverlay(dir, nil, ".")
			if err == nil {
				o.Close()
				t.Fatalf("%s: expected %q diagnostic", tc.alias, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: want %q, got %v", tc.alias, tc.want, err)
			}
		}
	})

	t.Run("promoted and interface cross targets diagnosed directly", func(t *testing.T) {
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc
import ("database/sql"; "io"; "time")
type Base struct{}
func (*Base) Run() {}
func (Base) Val() {}
type hidden struct{}
func (hidden) Get() string { return "" }
type Box[T any] struct{}
func (*Box[T]) Peek() {}
type Outer struct {
	Base
	hidden
	Box[hidden]
	io.Reader
	*sql.DB
	time.Time
}
`)
		for _, tc := range []struct{ target, want string }{
			{"(*svc.Outer).Run", "promoted method Run: select its declaring receiver (*svc.Base).Run"},
			{"svc.Outer.Val", "promoted method Val: select its declaring receiver svc.Base.Val"},
			{"(*svc.Outer).Get", `promoted method Get: select its declaring receiver via aop.Match("hidden.Get").In("sample/svc")`},
			{"(*svc.Outer).Peek", `promoted method Peek: select its declaring receiver via aop.Match("Box.Peek").In("sample/svc")`},
			{"(*svc.Outer).Read", "promoted method Read: select its declaring receiver (embedded interface io.Reader cannot be woven)"},
			{"(*svc.Outer).ExecContext", "promoted method ExecContext: (*sql.DB).ExecContext belongs to the Go standard library and cannot be woven"},
			{"svc.Outer.Year", "promoted method Year: time.Time.Year belongs to the Go standard library and cannot be woven"},
		} {
			writeOverlayFile(t, filepath.Join(dir, "main.go"), "package main\nimport (\"sample/asp\"; \"sample/svc\"; \"github.com/hyperf/hf/aop\")\nvar _ = aop.Weave("+tc.target+", aop.WithAspect(aop.Func(asp.Trace)))\n")
			if o, err := NewOverlay(dir, nil, "."); err == nil || !strings.Contains(err.Error(), tc.want) {
				if o != nil {
					o.Close()
				}
				t.Fatalf("%s: expected %q, got %v", tc.target, tc.want, err)
			}
		}
		writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("io"; "sample/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(io.Reader.Read, aop.WithAspect(aop.Func(asp.Trace)))
`)
		if o, err := NewOverlay(dir, nil, "."); err == nil || !strings.Contains(err.Error(), "concrete function") {
			if o != nil {
				o.Close()
			}
			t.Fatalf("expected concrete function diagnostic for interface method, got %v", err)
		}
	})

	t.Run("test-only package external test binding", func(t *testing.T) {
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Wrap(_ context.Context, p aop.Point) error { aop.SetValue(p, "woven"); return nil }
`)
		// Package with ONLY *_test.go files (no production GoFiles).
		writeOverlayFile(t, filepath.Join(dir, "testonly/export_test.go"), `package testonly
func Extra() string { return "plain" }
`)
		writeOverlayFile(t, filepath.Join(dir, "testonly/ext_test.go"), `package testonly_test
import ("testing"; "sample/asp"; "sample/testonly"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(testonly.Extra, aop.WithAspect(aop.Func(asp.Wrap))))
func TestOnly(t *testing.T) {
	if got := testonly.Extra(); got != "woven" {
		t.Fatalf("got %q, want woven", got)
	}
}
`)
		hf := filepath.Join(t.TempDir(), "hf.exe")
		buildHF := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
		buildHF.Dir = filepath.Join("..", "..")
		if out, err := buildHF.CombinedOutput(); err != nil {
			t.Fatalf("build hf: %v\n%s", err, out)
		}
		cmd := exec.CommandContext(t.Context(), hf, "test", "-count=1", "./testonly")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("hf test ./testonly: %v\n%s", err, out)
		}
	})

	t.Run("ambient go.work legacy .hf/aop rejected", func(t *testing.T) {
		ws := t.TempDir()
		app := filepath.Join(ws, "app")
		if err := os.MkdirAll(app, 0755); err != nil {
			t.Fatal(err)
		}
		testModule(t, app)
		writeOverlayFile(t, filepath.Join(app, "main.go"), "package sample\n")
		writeOverlayFile(t, filepath.Join(ws, "go.work"), "go 1.26.0\nuse ./app\n")
		writeOverlayFile(t, filepath.Join(ws, ".hf/aop/sample/bind.go"), "package sample\n")
		t.Setenv("GOWORK", "")
		if o, err := NewOverlay(app, nil, "."); err == nil || !strings.Contains(err.Error(), ".hf/aop") {
			if o != nil {
				o.Close()
			}
			t.Fatalf("expected ambient go.work legacy .hf/aop rejection, got %v", err)
		}
	})

	t.Run("nested aliases, closure aliases, named constants and coverpkg facade", func(t *testing.T) {
		dir := t.TempDir()
		testModule(t, dir)
		writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import (
	"context"
	"fmt"
	"time"
	"github.com/hyperf/hf/aop"
)
type Mode int
const ModeFast Mode = 7
type secretMode int
const Secret secretMode = 9
type Note struct{ V string }
type Box[T any] struct{ V T }
type Policy[T any] struct {
	Delay time.Duration
	Mode  Mode
	Kind  any
	Extra Box[T]
}
func (p Policy[T]) Process(_ context.Context, pt aop.Point) error {
	if err := pt.Proceed(); err != nil {
		return err
	}
	if _, ok := aop.Result[string](pt); ok {
		note, _ := aop.Annotation[Note](pt)
		aop.SetValue(pt, fmt.Sprintf("%s:%d:%v:%s", p.Delay, p.Mode, p.Kind, note.V))
	}
	return nil
}
type Pass struct{}
func (Pass) Process(_ context.Context, pt aop.Point) error { return pt.Proceed() }
`)
		writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc
type Kind int
const KindA Kind = 3
type Item struct{ Name string }
type Box[T any] struct{ V T }
func (b *Box[T]) Load() T { return b.V }
func Run() string { return "plain" }
`)
		writeOverlayFile(t, filepath.Join(dir, "mid/mid.go"), `package mid
import "sample/svc"
type Item = svc.Item
type ItemBox = svc.Box[Item]
`)
		writeOverlayFile(t, filepath.Join(dir, "main_test.go"), `package main
import (
	"testing"
	"time"
	"sample/asp"
	"sample/mid"
	"sample/svc"
	"github.com/hyperf/hf/aop"
)
type Inner = string
type Outer = []Inner
type MyMode = asp.Mode
const (
	timeout        = 5 * time.Second
	fastMode       = asp.ModeFast
	aliased MyMode = fastMode
	kindA          = svc.KindA
)
var _ = aop.Require(
	aop.Weave(svc.Run,
		aop.WithAspect(asp.Policy[Outer]{Delay: timeout, Mode: aliased, Kind: kindA}),
		aop.WithAnnotation(func() asp.Note {
			type local struct{ V string }
			type alias = local
			x := alias{V: "ok"}
			return asp.Note{V: x.V}
		}),
	),
	aop.Weave((*mid.ItemBox).Load, aop.WithAspect(asp.Pass{})),
)
func TestCrossAndCoverpkgFacade(t *testing.T) {
	if got := svc.Run(); got != "5s:7:3:ok" {
		t.Fatalf("got %q, want 5s:7:3:ok", got)
	}
	b := &svc.Box[svc.Item]{V: svc.Item{Name: "x"}}
	if got := b.Load().Name; got != "x" {
		t.Fatalf("got %q, want x", got)
	}
}
`)
		hf := filepath.Join(t.TempDir(), "hf.exe")
		buildHF := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
		buildHF.Dir = filepath.Join("..", "..")
		if out, err := buildHF.CombinedOutput(); err != nil {
			t.Fatalf("build hf: %v\n%s", err, out)
		}
		// -coverpkg covering github.com/hyperf/hf/aop/... forces importmap
		// entries for aop/internal/runtime when compiling aop itself.
		cmd := exec.CommandContext(t.Context(), hf, "go", "test", "-count=1", "-coverpkg=github.com/hyperf/hf/aop/...,./...", ".")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("hf go test -coverpkg: %v\n%s", err, out)
		}

		// Constant of unexported type from another package must be rejected cleanly.
		writeOverlayFile(t, filepath.Join(dir, "bad.go"), `package main
import ("sample/asp"; "sample/svc"; "github.com/hyperf/hf/aop")
const badSecret = asp.Secret
var _ = aop.Weave(svc.Run, aop.WithAspect(asp.Policy[int]{Kind: badSecret}))
`)
		if o, err := NewOverlay(dir, nil, "."); err == nil || !strings.Contains(err.Error(), "unexported type") {
			if o != nil {
				o.Close()
			}
			t.Fatalf("expected unexported constant type error, got %v", err)
		}
	})
}
