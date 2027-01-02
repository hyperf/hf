package aopcompiler

import (
	"strings"
	"testing"
)

const declarations = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type T struct{}
func (*T) Run(name string) {}
type Outer struct { T }
type Policy struct{}
type Wrapper struct{a.Aspect}
type Adapter struct{a.Func}
type inner struct{a.RequireContext}
type NeedsContext struct{inner}
func(NeedsContext)Process(context.Context,a.Point)error{return nil}
type NeedsError struct{a.RequireError}
func(*NeedsError)Process(context.Context,a.Point)error{return nil}
type PromotedContext struct{ *NeedsContext }
type PromotedError struct{ *NeedsError }
var policy Policy
var priority int
var f = Trace
func (Policy) Process(ctx context.Context, p a.Point) error { return p.Proceed() }
func Trace(ctx context.Context, p a.Point) error { return p.Proceed() }
var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))
`

func TestInvalidDeclarations(t *testing.T) {
	cfg := importConfig(t)
	for _, tc := range []struct{ name, from, to, want string }{
		{"bound method", "(*T).Run", "new(T).Run", "method expression"},
		{"promoted method", "(*T).Run", "(*Outer).Run", "promoted method Run: select its declaring receiver (*T).Run"},
		{"closure target", "(*T).Run", "func(){}", "concrete function"},
		{"interface method", "(*T).Run", "a.Aspect.Process", "concrete function"},
		{"variable target", "var _ = a.Weave((*T).Run", "var run = (*T).Run; var _ = a.Weave(run", "concrete function"},
		{"interface", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace))", "var x a.Aspect = Policy{}; var _ = a.Weave((*T).Run, a.WithAspect(x)", "concrete"},
		{"embedded interface", "a.Func(Trace)", "Wrapper{}", "concrete"},
		{"nil adapter", "a.Func(Trace)", "a.Func(nil)", "named function"},
		{"nil", "a.Func(Trace)", "nil", "concrete"},
		{"method value", "a.Func(Trace)", "a.Func(Policy{}.Process)", "named function"},
		{"function variable", "a.Func(Trace)", "a.Func(f)", "named function"},
		{"closure", "a.Func(Trace)", "a.Func(func(context.Context,a.Point)error{return nil})", "named function"},
		{"named var", "var _", "var binding", "package-level"},
		{"indirect", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))", "func install(){ _=a.Weave((*T).Run,a.WithAspect(Policy{})) }", "package-level"},
		{"options", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))", "var opt = a.WithAspect(Policy{}); var _ = a.Weave((*T).Run, opt)", "direct"},
		{"duplicate priority", "a.Func(Trace))", "a.Func(Trace)),a.WithPriority(1),a.WithPriority(2)", "at most one"},
		{"variable priority", "a.Func(Trace))", "a.Func(Trace)),a.WithPriority(priority)", "constant"},
		{"annotation priority", "a.WithAspect(a.Func(Trace))", "a.WithAnnotation(T{}),a.WithPriority(1)", "WithAspect"},
		{"no options", ", a.WithAspect(a.Func(Trace))", "", "WithAspect"},
		{"empty", "a.WithAspect(a.Func(Trace))", "a.WithAspect()", "at least one"},
		{"self", "(*T).Run", "Trace", "woven"},
		{"process", "(*T).Run", "Policy.Process", "Process"},
		{"recover", "Run(name string) {}", "Run(name string) { _ = (recover)() }", "direct recover"},
		{"no body", "Run(name string) {}", "Run(name string)", "unsupported target"},
		{"duplicate function", "a.Func(Trace)", "a.Func(Trace), a.Func(Trace)", "duplicate aspect"},
		{"duplicate instance", "a.Func(Trace)", "policy,policy", "duplicate aspect"},
		{"promoted adapter", "a.Func(Trace)", "Adapter{}", "concrete"},
		{"context", "a.Func(Trace)", "NeedsContext{}", "first"},
		{"error", "a.Func(Trace)", "&NeedsError{}", "last"},
		{"promoted context", "a.Func(Trace)", "PromotedContext{&NeedsContext{}}", "first"},
		{"promoted error", "a.Func(Trace)", "PromotedError{&NeedsError{}}", "last"},
		{"context option", "a.Func(Trace))", "Policy{}),a.WithRequireContext()", "first"},
		{"error option", "a.Func(Trace))", "Policy{}),a.WithRequireError()", "last"},
		{"empty require", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))", "var _ = a.Require()", "at least one"},
		{"require non weave", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))", "var _ = a.Require(a.Weave((*T).Run, a.WithAspect(a.Func(Trace))), a.Require())", "direct aop.Weave"},
		{"require ellipsis", "var _ = a.Weave((*T).Run, a.WithAspect(a.Func(Trace)))", "var _ = a.Require(nil...)", "slice expansion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(declarations, tc.from, tc.to, 1)
			badSource(t, cfg, src, tc.want)
		})
	}
}

func TestMultiRuleRequire(t *testing.T) {
	const data = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Policy struct{}
func (Policy) Process(ctx context.Context, p a.Point) error { return p.Proceed() }
func Trace(ctx context.Context, p a.Point) error { return p.Proceed() }
func One(x int) int { return x }
func Two(x int) int { return x }
var _ = a.Require(
	a.Weave(One, a.WithAspect(a.Func(Trace)), a.WithPriority(100)),
	a.Weave(One, a.WithAspect(Policy{}), a.WithPriority(50)),
	a.Weave(Two, a.WithAspect(a.Func(Trace))),
)
`
	planSample(t, importConfig(t), data)
}

func TestEscapedMarkers(t *testing.T) {
	cfg := importConfig(t)
	for _, call := range []string{`a.Match("Read")`, `a.WithRequireError()`, `a.Weave(Read)`, `a.OnAnnotation[Role](nil)`} {
		badSource(t, cfg, `package sample
import a "\x67ithub.com/hyperf/hf/aop"
type Role struct{}
func Read(){ _ = `+call+` }
`, "package-level")
	}
}

func TestOverriddenProcessIgnoresEmbeddedPointers(t *testing.T) {
	const data = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
type Guard struct { a.RequireContext }
func (*Guard) Process(context.Context, a.Point) error { return nil }
type Override struct { *Guard; *a.RequireError }
func (Override) Process(context.Context, a.Point) error { return nil }
func Work() {}
var _ = a.Weave(Work, a.WithAspect(Override{}))
`
	planSample(t, importConfig(t), data)
}
