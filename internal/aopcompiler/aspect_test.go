package aopcompiler

import (
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const accessSample = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type ID int
func Trace(ctx context.Context, p a.Point) error {
	// access
	return p.Proceed()
}
func Read(ctx context.Context, id ID, tags ...string) (int, string, error) {
	return 0, "", nil
}
var _ = a.Weave(Read, a.WithAspect(a.Func(Trace)))
`

func TestInvalidPointAccess(t *testing.T) {
	cfg := importConfig(t)
	for _, tc := range []struct{ body, want string }{
		{`_ = a.Arg[ID](p, "tenant")`, `missing parameter "tenant"`},
		{`_ = a.Arg[ID](p, "_")`, `missing parameter "_"`},
		{`_ = a.Arg[ID](p, "")`, `missing parameter ""`},
		{`_ = a.Arg[string](p, "tags")`, `parameter "tags" has type []string`},
		{`_ = a.Arg[ID](p, "ctx")`, `parameter "ctx" has type context.Context`},
		{`_ = a.Arg[ID](p, "id"); a.SetArg(p, "id", 1)`, "got int"},
		{`_, _ = a.Result[string](p)`, "result 0 has type int, got string"},
		{`a.SetResult(p, 1, 1)`, "result 1 has type string, got int"},
		{`a.SetResult(p, -1, 0)`, "business result -1 is out of range"},
		{`_, _ = a.Result[error](p, 2)`, "business result 2 is out of range"},
		{`_, _ = a.Result[int](p, 0, 1)`, "at most one"},
		{`a.SetResult(p, 0, 0, 1)`, "too many arguments"},
		{`a.SetResult(p, 0, []int{0}...)`, "non-variadic"},
		{`_, _ = a.Result[int](p, []int{0}...)`, "at most one"},
		{`_ = a.Receiver[any](p)`, "no receiver"},
		{`_, _ = a.Annotation[int](p)`, "named struct"},
		{`_ = struct{ P a.Point }{p}`, "use Point directly"},
		{`_ = []a.Point{p}`, "use Point directly"},
		{`_ = any(p)`, "use Point directly"},
		{`q := a.Point(p); go q.Proceed()`, "use Point directly"},
		{`defer a.SetValue(a.Point(p), 1)`, "use Point directly"},
		{`var s []a.Point; s = append(s, p); _ = s`, "use Point directly"},
		{`_ = new(p)`, "use Point directly"},
		{`panic(p)`, "use Point directly"},
		{`defer (a.Point).Proceed(p)`, "defer"},
		{`defer (a.Point).ProceedContext(p, ctx)`, "defer"},
		{`var box struct{ P a.Point }; box.P = p`, "cannot store Point"},
		{`var x any = p; _ = x`, "cannot assign Point"},
		{`q := p; _ = &q`, "use Point directly"},
		{`q := p; go q.Proceed()`, "synchronous"},
		{`q := p; defer a.SetValue(q, 0)`, "defer"},
		{`var q a.Point; f := func() { q.Proceed() }; q = p; f()`, "synchronous"},
		{`next := p.Proceed; next()`, "direct synchronous"},
		{`go p.Proceed()`, "synchronous"},
		{`go a.SetArg(p, "id", ID(1))`, "synchronous"},
		{`go func(){ func(){ p.Meta() }() }()`, "synchronous"},
		{`go func(q a.Point){ q.Proceed() }(p)`, "synchronous"},
		{`next := func(){ p.Proceed() }; next()`, "synchronous"},
		{`_ = any(func(){ p.Proceed() })`, "synchronous"},
		{`var s []func(); s = append(s, func(){ p.Proceed() }); _ = s`, "synchronous"},
		{`go func(fn func()){ fn() }(func(){ p.Proceed() })`, "synchronous"},
		{`defer func(fn func()){ fn() }(func(){ p.Proceed() })`, "defer"},
		{`defer (p.Proceed)()`, "defer"},
		{`defer func(){ p.ProceedContext(ctx) }()`, "defer"},
		{`defer a.SetArg(p, "id", ID(2))`, "defer"},
		{`defer func(){ func(){ a.SetValue(p, 0) }() }()`, "defer"},
		{`defer func(q a.Point){ a.SetValue(q, 0) }(p)`, "defer"},
		{`k := "id"; defer a.SetArg(p, k, ID(0))`, "defer"},
		{`i := 0; defer a.SetResult(p, i, 0)`, "defer"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			badSource(t, cfg, strings.Replace(accessSample, "// access", tc.body, 1), tc.want)
		})
	}
}

func TestPointResultRoles(t *testing.T) {
	cfg := importConfig(t)
	src := strings.Replace(accessSample, "// access", "_, _ = a.Result[int](p)", 1)
	noValue := strings.Replace(src, `(int, string, error) {
	return 0, "", nil`, `error {
	return nil`, 1)
	// Report both the access in Trace and the target declaration.
	badSource(t, cfg, noValue, "requires a business result", "bad.go:5:", "bad.go:8")
}

func TestGenericPointBindings(t *testing.T) {
	const data = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Item[T any] struct{ X T }
type Items[T any] = []*Item[T]
type Observe[T any] struct{}
func (*Observe[T]) Process(ctx context.Context, p a.Point) error {
	defer func(){ _, _ = a.Result[[]*Item[T]](p); _ = p.Meta() }()
	a.SetArg(p, "ctx", ctx)
	type Batch = []T
	func(){ _ = (a.Arg[Batch])((p), "values") }()
	a.SetValue(p, []*Item[T]{})
	_, _ = a.Result[Items[T]](p, 0)
	return p.ProceedContext(ctx)
}
func Trace[T any](ctx context.Context, p a.Point) error {
 type Local[U any] = []T
 _ = a.Arg[Local[int]](p,"values")
	_ = a.Receiver[interface{ Fetch(context.Context, ...T) ([]*Item[T], error) }](p)
	_, _ = a.Annotation[Item[T]](p)
	go func(string){}(p.Meta().Method)
	defer func(error){}(p.Proceed())
	return p.Proceed()
}
type Repo[T any] struct{}
func (*Repo[T]) Fetch(ctx context.Context, values ...T) ([]*Item[T], error) { return nil, nil }
var _ = a.Weave((*Repo[int]).Fetch, a.WithAspect(&Observe[int]{}, a.Func(Trace[int])), a.WithAnnotation(Item[int]{}))
`
	cfg := importConfig(t)
	targets := planSample(t, cfg, data)
	if len(targets) != 1 || len(targets[0].instances) != 1 || len(targets[0].instances[0].hooks) != 2 {
		t.Fatalf("expected two aspects on one exact instance, got %+v", targets)
	}
	hooks := targets[0].instances[0].hooks
	want := []slot{{index: 0, read: true, write: true}, {name: "ctx", write: true}, {name: "values", index: 1, read: true}}
	if !hooks[0].setContext || !hooks[0].proceedContext || !slices.Equal(hooks[0].slots, want) {
		t.Fatalf("unexpected bindings: %+v", hooks[0])
	}
	if len(hooks[1].receivers) != 1 || len(hooks[1].reads) != 1 {
		t.Fatalf("unexpected bindings: %+v", hooks[1])
	}
	badSource(t, cfg, strings.Replace(data, "Observe[int]", "Observe[string]", 1), "result 0 has type")
	badSource(t, cfg, strings.Replace(data, "Trace[int]", "Trace[string]", 1), "parameter \"values\" has type")
}

func planSample(t *testing.T, cfg, data string) []target {
	t.Helper()
	u := &unit{fset: token.NewFileSet(), files: []*source{{path: "sample.go", data: []byte(data)}}}
	deps, err := imports(u.fset, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.check("sample", deps); err != nil {
		t.Fatal(err)
	}
	targets, err := u.plan()
	if err != nil {
		t.Fatal(err)
	}
	return targets
}

func TestMatchGenericProcess(t *testing.T) {
	const data = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Job[C interface{ Custom() E }, E any] struct{}
func (Job[C,E]) Load() {}
func (Job[C,E]) Process(C, a.Point) error { return nil }
type Narrow[C interface{ Err() E }, E ~int] struct{}
func (Narrow[C,E]) Process(C, a.Point) error { return nil }
type Policy[C interface{ Err() E }, E any] struct{}
func (Policy[C,E]) Process(C, a.Point) error { return nil }
var _ a.Aspect = Policy[context.Context,error]{}
func Trace(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.Require(a.Weave(a.Match("*.*"), a.WithAspect(a.Func(Trace))))
`
	var got []string
	cfg := importConfig(t)
	for _, target := range planSample(t, cfg, data) {
		got = append(got, target.name())
	}
	if !slices.Equal(got, []string{"Job.Load", "Job.Process", "Narrow.Process"}) {
		t.Fatalf("matched %v, want only Job and Narrow methods", got)
	}
	ambiguous := strings.Replace(data, "Custom() E", "Done() <-chan E", 1)
	badSource(t, cfg, ambiguous, "Job.Process", "exact instance")
	planSample(t, cfg, strings.Replace(ambiguous, "*.*", "Job.Load", 1))
	excluded := strings.Replace(ambiguous, `a.Match("*.*")`, `a.Match("Job.*").Exclude("Job.Process")`, 1)
	if got := planSample(t, cfg, excluded); len(got) != 1 || got[0].name() != "Job.Load" {
		t.Fatalf("unexpected selection after Exclude: %v", got)
	}
}

func TestChainedProcessConstraints(t *testing.T) {
	const src = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Job[C interface{ Err() E }, E interface{ Error() V }, V any] struct{}
func (Job[C,E,V]) Process(C, a.Point) error { return nil }
func (Job[C,E,V]) Load() {}
func Trace(_ context.Context,p a.Point) error {return p.Proceed()}
var _ = a.Weave(a.Match("Job.*"), a.WithAspect(a.Func(Trace)))
`
	cfg := importConfig(t)
	if got := planSample(t, cfg, src); len(got) != 1 || got[0].name() != "Job.Load" {
		t.Fatal("Job[context.Context,error,string] implements Aspect")
	}
	if got := planSample(t, cfg, strings.Replace(src, "V any", "V ~int", 1)); len(got) != 2 {
		t.Fatal("Error() string cannot satisfy Error() V with V ~int")
	}
}

func TestListenerValidatesPointWithoutTargets(t *testing.T) {
	cfg := importConfig(t)
	const tmpl = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Trace struct{}
func Watch(ctx context.Context, p a.Point) error {
	// body
	return p.Proceed()
}
var _ = a.OnAnnotation[Trace](a.Func(Watch))
`
	for _, tc := range []struct{ body, want string }{
		{`go p.Proceed()`, "synchronous"},
		{`defer a.SetArg(p, "id", 1)`, "defer"},
		{`defer a.SetValue(p, 1)`, "defer"},
		{`q := p; go q.Proceed()`, "synchronous"},
		{`q := p; defer a.SetValue(q, 1)`, "defer"},
		{`_ = struct{ P a.Point }{p}`, "use Point directly"},
		{`_, _ = a.Annotation[int](p)`, "named struct"},
		{`_ = a.Arg[int](p, "")`, `missing parameter ""`},
		{`a.SetArg(p, "_", 1)`, `missing parameter "_"`},
		{`_, _ = a.Result[int](p, -1)`, "out of range"},
		{`_, _ = a.Result[int](p, 0, 1)`, "at most one"},
		{`a.SetResult(p, 1, []int{0}...)`, "non-variadic"},
		{`k := "id"; defer a.SetArg(p, k, 1)`, "defer"},
		{`i := 0; defer a.SetResult(p, i, 1)`, "defer"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			badSource(t, cfg, strings.Replace(tmpl, "// body", tc.body, 1), tc.want)
		})
	}

	// Valid standalone listener (target-dependent arg/result/receiver checks run once bound) still compiles.
	planSample(t, cfg, strings.Replace(tmpl, "// body", `
	defer func() { _, _ = a.Result[string](p); _ = p.Meta() }()
	_ = a.Receiver[any](p)
	_ = a.Arg[string](p, "id")
	a.SetArg(p, "id", "ok")
	_, _ = a.Annotation[Trace](p)
	a.SetResult(p, 0, "v")
`, 1))

	// Generic aspect standalone listener validates substituted types without targets.
	badSource(t, cfg, `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Trace struct{}
func Watch[T any](_ context.Context, p a.Point) error {
	_, _ = a.Annotation[T](p)
	return p.Proceed()
}
var _ = a.OnAnnotation[Trace](a.Func(Watch[int]))
`, "named struct")

	// Cross-package standalone listener validates the imported aspect body without local targets.
	dir := t.TempDir()
	testModule(t, dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	writeOverlayFile(t, filepath.Join(dir, "impl/impl.go"), `package impl
import ("context"; a "github.com/hyperf/hf/aop")
func Bad(_ context.Context, p a.Point) error {
	go p.Proceed()
	return nil
}
`)
	writeOverlayFile(t, filepath.Join(dir, "reg/reg.go"), `package reg
import ("sample/impl"; a "github.com/hyperf/hf/aop")
type Trace struct{}
var _ = a.OnAnnotation[Trace](a.Func(impl.Bad))
`)
	if _, err := inspectPlans(dir, nil, "./reg"); err == nil || !strings.Contains(err.Error(), "synchronous") {
		t.Fatalf("expected cross-package listener validation error, got %v", err)
	}

	// Pure metadata annotation without any listener stays valid.
	planSample(t, cfg, `package sample
import a "github.com/hyperf/hf/aop"
type MetaOnly struct{}
func Run() {}
var _ = a.Weave(Run, a.WithAnnotation(MetaOnly{}))
`)
}

func TestTypeMismatchSuggestion(t *testing.T) {
	dir := t.TempDir()
	testModule(t, dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	writeOverlayFile(t, filepath.Join(dir, "types/types.go"), `package types
type Token struct{ V string }
type hidden struct{}
func MakeHidden() hidden { return hidden{} }
`)
	// Same-package type with aliased import "a" across all four read/write accessors.
	for _, tc := range []struct {
		name, access, want string
	}{
		{"Arg", `_ = a.Arg[int](p, "id")`, "use a.Arg[UserID]"},
		{"SetArg", `a.SetArg(p, "id", 1)`, "use a.SetArg[UserID]"},
		{"Result", `_, _ = a.Result[int](p)`, "use a.Result[UserID]"},
		{"SetResult", `a.SetResult(p, 0, 1)`, "use a.SetResult[UserID]"},
		{"SetValue", `a.SetValue(p, 1)`, "use a.SetValue[UserID]"},
	} {
		t.Run("local/"+tc.name, func(t *testing.T) {
			pkgDir := filepath.Join(dir, "diag_"+tc.name)
			writeOverlayFile(t, filepath.Join(pkgDir, "diag.go"), `package diag
import ("context"; a "github.com/hyperf/hf/aop")
type UserID int64
func Watch(_ context.Context, p a.Point) error {
	`+tc.access+`
	return p.Proceed()
}
func Read(id UserID) UserID { return id }
var _ = a.Weave(Read, a.WithAspect(a.Func(Watch)))
`)
			_, err := inspectPlans(dir, nil, "./diag_"+tc.name)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			msg := err.Error()
			forbid := "use a." + tc.name + "[sample/diag_" + tc.name + "."
			if !strings.Contains(msg, tc.want) || strings.Contains(msg, forbid) || strings.Contains(msg, "aop."+tc.name) {
				t.Fatalf("got %q, want %q without %q", msg, tc.want, forbid)
			}
			if !strings.Contains(msg, "diag.go:5:") || !strings.Contains(msg, "diag.go:8)") {
				t.Fatalf("missing aspect or target location: %q", msg)
			}
		})
	}
	// Dot import omits the package prefix in the suggestion.
	writeOverlayFile(t, filepath.Join(dir, "diag_dot/diag.go"), `package diag
import ("context"; . "github.com/hyperf/hf/aop")
type UserID int64
func Watch(_ context.Context, p Point) error {
	_ = Arg[int](p, "id")
	return p.Proceed()
}
func Read(id UserID) {}
var _ = Weave(Read, WithAspect(Func(Watch)))
`)
	if _, err := inspectPlans(dir, nil, "./diag_dot"); err == nil || !strings.Contains(err.Error(), "use Arg[UserID]") {
		t.Fatalf("dot import suggestion: got %v", err)
	}

	// Cross-package aspect: imported with alias -> uses alias; not imported -> explains missing import; unexported -> explains unexported.
	writeOverlayFile(t, filepath.Join(dir, "adv_aliased/adv.go"), `package adv_aliased
import ("context"; a "github.com/hyperf/hf/aop"; tk "sample/types")
var _ tk.Token
func Watch(_ context.Context, p a.Point) error {
	_ = a.Arg[int](p, "tok")
	return p.Proceed()
}
`)
	writeOverlayFile(t, filepath.Join(dir, "adv_noimp/adv.go"), `package adv_noimp
import ("context"; a "github.com/hyperf/hf/aop")
func Watch(_ context.Context, p a.Point) error {
	_ = a.Arg[int](p, "tok")
	return p.Proceed()
}
`)
	writeOverlayFile(t, filepath.Join(dir, "adv_unexp/adv.go"), `package adv_unexp
import ("context"; a "github.com/hyperf/hf/aop")
func Watch(_ context.Context, p a.Point) error {
	_, _ = a.Result[int](p)
	return p.Proceed()
}
`)
	writeOverlayFile(t, filepath.Join(dir, "use_aliased/app.go"), `package use_aliased
import ("sample/adv_aliased"; "sample/types"; a "github.com/hyperf/hf/aop")
func Run(tok types.Token) {}
var _ = a.Weave(Run, a.WithAspect(a.Func(adv_aliased.Watch)))
`)
	writeOverlayFile(t, filepath.Join(dir, "use_noimp/app.go"), `package use_noimp
import ("sample/adv_noimp"; "sample/types"; a "github.com/hyperf/hf/aop")
func Run(tok types.Token) {}
var _ = a.Weave(Run, a.WithAspect(a.Func(adv_noimp.Watch)))
`)
	writeOverlayFile(t, filepath.Join(dir, "use_unexp/app.go"), `package use_unexp
import ("sample/adv_unexp"; a "github.com/hyperf/hf/aop")
type secret struct{}
func Run() secret { return secret{} }
var _ = a.Weave(Run, a.WithAspect(a.Func(adv_unexp.Watch)))
`)

	if _, err := inspectPlans(dir, nil, "./use_aliased"); err == nil || !strings.Contains(err.Error(), "use a.Arg[tk.Token]") {
		t.Fatalf("aliased import suggestion: got %v", err)
	}
	if _, err := inspectPlans(dir, nil, "./use_noimp"); err == nil || !strings.Contains(err.Error(), `import "sample/types"`) || strings.Contains(err.Error(), "use a.Arg[") {
		t.Fatalf("missing import explanation: got %v", err)
	}
	if _, err := inspectPlans(dir, nil, "./use_unexp"); err == nil || !strings.Contains(err.Error(), "unexported") || strings.Contains(err.Error(), "use a.Result[") {
		t.Fatalf("unexported type explanation: got %v", err)
	}

	// Target type parameter (*types.TypeParam) must explain instead of emitting invalid use a.Arg[T].
	writeOverlayFile(t, filepath.Join(dir, "use_tparam/app.go"), `package use_tparam
import ("context"; a "github.com/hyperf/hf/aop")
func Watch(_ context.Context, p a.Point) error {
	_ = a.Arg[int](p, "x")
	return p.Proceed()
}
func Echo[T any](x T) T { return x }
var _ = a.Weave(a.Match("Echo"), a.WithAspect(a.Func(Watch)))
`)
	if _, err := inspectPlans(dir, nil, "./use_tparam"); err == nil || !strings.Contains(err.Error(), "type parameter T") || strings.Contains(err.Error(), "use a.Arg[T]") {
		t.Fatalf("type param explanation: got %v", err)
	}

	// Shadowed local type and shadowed import alias must not suggest uncompilable expressions.
	writeOverlayFile(t, filepath.Join(dir, "use_shadow/app.go"), `package use_shadow
import ("context"; "sample/types"; a "github.com/hyperf/hf/aop")
var _ types.Token
type UserID int64
func WatchLocal(_ context.Context, p a.Point) error {
	UserID := 1
	_ = UserID
	_ = a.Arg[int](p, "id")
	return p.Proceed()
}
func ReadLocal(id UserID) {}
var _ = a.Weave(ReadLocal, a.WithAspect(a.Func(WatchLocal)))
`)
	if _, err := inspectPlans(dir, nil, "./use_shadow"); err == nil || !strings.Contains(err.Error(), "shadowed") || strings.Contains(err.Error(), "use a.Arg[UserID]") {
		t.Fatalf("shadowed local type explanation: got %v", err)
	}
	writeOverlayFile(t, filepath.Join(dir, "use_shadow_imp/app.go"), `package use_shadow_imp
import ("context"; "sample/types"; a "github.com/hyperf/hf/aop")
func WatchImp(_ context.Context, p a.Point) error {
	types := 1
	_ = types
	_ = a.Arg[int](p, "tok")
	return p.Proceed()
}
func ReadImp(tok types.Token) {}
var _ = a.Weave(ReadImp, a.WithAspect(a.Func(WatchImp)))
`)
	if _, err := inspectPlans(dir, nil, "./use_shadow_imp"); err == nil || !strings.Contains(err.Error(), "shadowed") || strings.Contains(err.Error(), "use a.Arg[types.Token]") {
		t.Fatalf("shadowed import explanation: got %v", err)
	}

	// Cross-package anonymous struct with unexported field must not suggest an unmatchable literal type.
	writeOverlayFile(t, filepath.Join(dir, "use_anon/app.go"), `package use_anon
import ("sample/adv_noimp"; a "github.com/hyperf/hf/aop")
func Run(tok struct{ v int }) {}
var _ = a.Weave(Run, a.WithAspect(a.Func(adv_noimp.Watch)))
`)
	if _, err := inspectPlans(dir, nil, "./use_anon"); err == nil || !strings.Contains(err.Error(), "unexported field v") || strings.Contains(err.Error(), "use a.Arg[") {
		t.Fatalf("anonymous unexported struct explanation: got %v", err)
	}

	// Cross-package unexported alias to a visible built-in type unfolds cleanly to use a.Arg[int].
	writeOverlayFile(t, filepath.Join(dir, "use_alias_builtin/app.go"), `package use_alias_builtin
import ("sample/adv_unexp"; a "github.com/hyperf/hf/aop")
type hiddenStr = string
func Run() hiddenStr { return "" }
var _ = a.Weave(Run, a.WithAspect(a.Func(adv_unexp.Watch)))
`)
	if _, err := inspectPlans(dir, nil, "./use_alias_builtin"); err == nil || !strings.Contains(err.Error(), "use a.Result[string]") {
		t.Fatalf("unexported alias to built-in suggestion: got %v", err)
	}
}

func TestPointHelpersAndAliases(t *testing.T) {
	cfg := importConfig(t)
	// Fast-path: same-package helpers, aspect methods (pointer & value), method expressions,
	// multi-hop forwarding, two Point params, generic helpers (explicit & inferred),
	// generic aspect receiver methods, mutual recursion, local aliases, and immediate closures.
	const src = `package sample
import ("context"; a "github.com/hyperf/hf/aop")

type Tag struct{ Name string }
type Service struct{}
func (*Service) Work(ctx context.Context, id int, key string) (string, error) { return "", nil }

type BaseHelper struct{}
func (BaseHelper) readKey(p a.Point) { _ = a.Arg[string](p, "key") }
type Helper struct{ BaseHelper }
func (*Helper) readRecv(p a.Point) { _ = a.Receiver[*Service](p) }

func step1(p a.Point) { step2(p) }
func step2(p a.Point) { _, _ = a.Annotation[Tag](p) }
func both(p1, p2 a.Point) {
	_ = a.Arg[int](p1, "id")
	a.SetValue(p2, "ok")
}
func recA(p a.Point, n int) {
	if n > 0 {
		recB(p, n-1)
	}
}
func recB(p a.Point, n int) {
	_ = p.Meta()
	if n > 0 {
		recA(p, n-1)
	}
}
func readGeneric[T any](p a.Point, _ T) { _ = a.Arg[T](p, "id") }
func writeGeneric[T any](p a.Point)     { a.SetValue(p, *new(T)) }
func genericAlias[P interface{ Proceed() error }](x P) {
	q := x
	_ = q
}

type Audit[T any] struct{}
func (au *Audit[T]) Process(ctx context.Context, p a.Point) error {
	q := p
	var r a.Point
	r = q
	if ctx != nil {
		r = p
	}
	q, x := p, 1
	_ = x
	_ = p
	au.check(ctx, r)
	defer au.logDone(q)
	func(inner a.Point) {
		var h Helper
		h.readKey(inner)
		(*Helper).readRecv(&h, inner)
	}(r)
	step1(p)
	both(p, q)
	recA(p, 2)
	readGeneric(p, 0)
	writeGeneric[T](p)
	genericAlias(p)
	runSync(func() error { return p.Proceed() })
	_ = (a.Point).Proceed(r)
	return (a.Point).ProceedContext(r, ctx)
}
func runSync(fn func() error) { _ = fn() }
func (au *Audit[T]) check(ctx context.Context, p a.Point) {
	a.SetArg(p, "ctx", ctx)
}
func (au *Audit[T]) logDone(p a.Point) {
	_, _ = a.Result[T](p)
	_ = p.Meta()
}

var _ = a.Weave((*Service).Work, a.WithAspect(&Audit[string]{}), a.WithAnnotation(Tag{Name: "t"}))
`
	targets := planSample(t, cfg, src)
	if len(targets) != 1 || len(targets[0].hooks) != 1 {
		t.Fatalf("expected 1 target with 1 hook, got %+v", targets)
	}
	h := targets[0].hooks[0]
	if h.dynamic {
		t.Fatalf("same-package helpers and local aliases must stay on fast path, got dynamic (%s)", h.dynamicReason)
	}
	if !h.proceedContext || !h.setContext || len(h.receivers) != 1 || len(h.reads) != 1 {
		t.Fatalf("incomplete fast-path inference: %+v", h)
	}
	// Verify all 4 slots (ctx write, key read, id read, result[0] read/write) were inferred.
	if len(h.slots) != 4 {
		t.Fatalf("expected 4 inferred slots, got %+v", h.slots)
	}

	// Errors inside same-package helpers must still be caught at compile time.
	for _, tc := range []struct{ name, extra, want string }{
		{"missing_param", `func bad(p a.Point) { _ = a.Arg[int](p, "nope") }`, `missing parameter "nope"`},
		{"wrong_type", `func bad(p a.Point) { _ = a.Arg[string](p, "id") }`, `use a.Arg[int]`},
		{"defer_write", `func bad(p a.Point) { a.SetResult(p, 0, 1) }`, `cannot defer SetResult`},
		{"defer_proceed", `func bad(p a.Point) { _ = p.Proceed() }`, `cannot defer Proceed`},
		{"go_helper", `func bad(p a.Point) { go p.Proceed() }`, `synchronous`},
		{"return_point", `func bad(p a.Point) a.Point { return p }`, `use Point directly`},
		{"named_return_escape", `func bad(p a.Point) (out a.Point) { out = p; return }`, `cannot store Point`},
		{"global_escape", `var saved a.Point; func bad(p a.Point) { saved = p }`, `cannot store Point`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := "bad(p)"
			if strings.HasPrefix(tc.name, "defer_") {
				call = "defer bad(p)"
			}
			body := `package sample
import ("context"; a "github.com/hyperf/hf/aop")
` + tc.extra + `
func Trace(_ context.Context, p a.Point) error { ` + call + `; return p.Proceed() }
func Target(id int) (int, error) { return id, nil }
var _ = a.Weave(Target, a.WithAspect(a.Func(Trace)))
`
			badSource(t, cfg, body, tc.want)
		})
	}

	// Calling a write helper synchronously AND in defer must still reject the deferred call.
	badSource(t, cfg, `package sample
import ("context"; a "github.com/hyperf/hf/aop")
func mutate(p a.Point) { a.SetArg(p, "id", 1) }
func Trace(_ context.Context, p a.Point) error {
	mutate(p)
	defer mutate(p)
	return p.Proceed()
}
func Target(id int) int { return id }
var _ = a.Weave(Target, a.WithAspect(a.Func(Trace)))
`, "cannot defer SetArg")

	// go calling a same-package helper must still be rejected.
	badSource(t, cfg, `package sample
import ("context"; a "github.com/hyperf/hf/aop")
func read(p a.Point) { _ = p.Meta() }
func Trace(_ context.Context, p a.Point) error {
	go read(p)
	return p.Proceed()
}
func Target(id int) int { return id }
var _ = a.Weave(Target, a.WithAspect(a.Func(Trace)))
`, "synchronous")

	// Self-recursive helper deferring itself into a write must be rejected.
	badSource(t, cfg, `package sample
import ("context"; a "github.com/hyperf/hf/aop")
func rec(p a.Point, n int) {
	if n > 0 {
		defer rec(p, n-1)
		return
	}
	a.SetResult(p, 0, 1)
}
func Trace(_ context.Context, p a.Point) error {
	rec(p, 1)
	return p.Proceed()
}
func Target(id int) int { return id }
var _ = a.Weave(Target, a.WithAspect(a.Func(Trace)))
`, "cannot defer SetResult")

	// Polymorphic generic recursion with changing type args falls back to dynamic
	// rather than silently dropping the second annotation/slot.
	polyTargets := planSample(t, cfg, `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type AnnA struct{}
type AnnB struct{}
func readBoth[T any](p a.Point, more bool) {
	_, _ = a.Annotation[T](p)
	if more {
		readBoth[AnnB](p, false)
	}
}
func Trace(_ context.Context, p a.Point) error {
	readBoth[AnnA](p, true)
	return p.Proceed()
}
func Target(id int) int { return id }
var _ = a.Weave(Target, a.WithAspect(a.Func(Trace)), a.WithAnnotation(AnnA{}, AnnB{}))
`)
	if len(polyTargets) != 1 || len(polyTargets[0].hooks) != 1 || !polyTargets[0].hooks[0].dynamic {
		t.Fatalf("expected polymorphic generic recursion to fall back dynamically, got %+v", polyTargets)
	}
}

func TestPointDynamicFallbackAndExplain(t *testing.T) {
	cfg := importConfig(t)
	for _, tc := range []struct {
		name, extra, body, wantReason string
	}{
		{"var_arg_name", "", `k := "id"; _ = a.Arg[ID](p, k)`, "Arg variable name"},
		{"var_setarg_name", "", `k := "id"; a.SetArg(p, k, ID(1))`, "SetArg variable name"},
		{"var_result_index", "", `i := 0; _, _ = a.Result[int](p, i)`, "Result variable index"},
		{"var_setresult_index", "", `i := 1; a.SetResult(p, i, "x")`, "SetResult variable index"},
		{"func_var", `func take(p a.Point) { _ = p.Meta() }`, `fn := take; fn(p)`, "fn"},
		{"iface_method", `type H interface{ Handle(a.Point) }; var h H`, `h.Handle(p)`, "h.Handle"},
		{"variadic_helper", `func many(ps ...a.Point) { _ = ps }`, `many(p)`, "many"},
		{"func_lit_variadic", "", `func(ps ...a.Point) { _ = ps }(p)`, "func literal"},
		{"arg_func_value", "", `get := a.Arg[ID]; _ = get(p, "id")`, "get"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(accessSample, "// access", tc.body, 1) + "\n" + tc.extra
			targets := planSample(t, cfg, src)
			if len(targets) != 1 || len(targets[0].hooks) != 1 {
				t.Fatalf("unexpected targets: %+v", targets)
			}
			h := targets[0].hooks[0]
			if !h.dynamic || h.dynamicReason != tc.wantReason {
				t.Fatalf("got dynamic=%t reason=%q, want true %q", h.dynamic, h.dynamicReason, tc.wantReason)
			}
		})
	}

	// Cross-package helper triggers dynamic fallback on that layer only, while sibling fast-path
	// layers and cross-package aspects calling their own same-package helpers remain static.
	dir := t.TempDir()
	testModule(t, dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	writeOverlayFile(t, filepath.Join(dir, "ext/ext.go"), `package ext
import a "github.com/hyperf/hf/aop"
func Log(p a.Point) { _ = p.Meta() }
`)
	writeOverlayFile(t, filepath.Join(dir, "adv/adv.go"), `package adv
import ("context"; a "github.com/hyperf/hf/aop")
type SamePkg struct{}
func (s SamePkg) Process(_ context.Context, p a.Point) error {
	s.touch(p)
	return p.Proceed()
}
func (SamePkg) touch(p a.Point) { _ = a.Arg[int](p, "n") }
`)
	writeOverlayFile(t, filepath.Join(dir, "app/app.go"), `package app
import ("context"; "sample/adv"; "sample/ext"; a "github.com/hyperf/hf/aop")
func Fast(_ context.Context, p a.Point) error {
	_ = a.Arg[int](p, "n")
	return p.Proceed()
}
func Dyn(_ context.Context, p a.Point) error {
	defer ext.Log(p)
	return p.Proceed()
}
func Work(n int) int { return n }
var _ = a.Weave(Work, a.WithAspect(a.Func(Fast), a.Func(Dyn), adv.SamePkg{}))
`)
	plans, err := inspectPlans(dir, nil, "./app")
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || len(plans[0].targets) != 1 || len(plans[0].targets[0].hooks) != 3 {
		t.Fatalf("unexpected plans: %+v", plans)
	}
	hooks := plans[0].targets[0].hooks
	if hooks[0].dynamic || !hooks[1].dynamic || hooks[1].dynamicReason != "ext.Log" || hooks[2].dynamic {
		t.Fatalf("expected [fast, dynamic(ext.Log), fast], got %+v", hooks)
	}
	explained := plans[0].explain(plans[0].targets[0])
	if !strings.Contains(explained, "dynamic (ext.Log)") || strings.Count(explained, "dynamic (") != 1 {
		t.Fatalf("unexpected explain output:\n%s", explained)
	}

	// go calling a cross-package helper must still be rejected at compile time.
	writeOverlayFile(t, filepath.Join(dir, "badgo/app.go"), `package badgo
import ("context"; "sample/ext"; a "github.com/hyperf/hf/aop")
func Bad(_ context.Context, p a.Point) error {
	go ext.Log(p)
	return p.Proceed()
}
func Work(n int) int { return n }
var _ = a.Weave(Work, a.WithAspect(a.Func(Bad)))
`)
	if _, err := inspectPlans(dir, nil, "./badgo"); err == nil || !strings.Contains(err.Error(), "synchronous") {
		t.Fatalf("expected go ext.Log(p) error, got %v", err)
	}

	// Standalone OnAnnotation listener using a cross-package helper compiles cleanly.
	writeOverlayFile(t, filepath.Join(dir, "listen/listen.go"), `package listen
import ("context"; "sample/ext"; a "github.com/hyperf/hf/aop")
type Mark struct{}
func Watch(_ context.Context, p a.Point) error {
	ext.Log(p)
	return p.Proceed()
}
var _ = a.OnAnnotation[Mark](a.Func(Watch))
`)
	if _, err := inspectPlans(dir, nil, "./listen"); err != nil {
		t.Fatalf("standalone listener with cross-package helper failed: %v", err)
	}
}
