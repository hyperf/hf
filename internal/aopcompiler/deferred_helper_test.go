package aopcompiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeferredHelperResolution(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "listener/listener.go"), `package listener
import ("context"; a "github.com/hyperf/hf/aop")
type Mark struct{}
func audit(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.OnAnnotation[Mark](a.Func(audit))
`)
	writeOverlayFile(t, filepath.Join(dir, "ext/ext.go"), `package ext
import ("context"; a "github.com/hyperf/hf/aop"; "sample/listener"; "sample/other")
type Alias = other.ID
type Info struct{}
type Local struct{}
type Box[T any] struct{}
func audit(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.OnAnnotation[Local](a.Func(audit))
func Top(p a.Point) { Log(p) }
func Log(p a.Point) { _ = p.Meta() }
var _ = a.Require(a.Weave(Log, a.WithAnnotation(Local{})))
func Forward(p a.Point) { Record(p) }
//hyperf:annotation listener.Mark
func Record(p a.Point) { _ = p.Meta() }
//hyperf:annotation Info
func Metadata(p a.Point) { _ = p.Meta() }
func Read[T any](p a.Point) { _ = p.Meta() }
var _ = a.Require(a.Weave(Read[Local], a.WithAnnotation(listener.Mark{})))
var _ = a.Require(a.Weave(Read[map[string][]*Box[Local]], a.WithAnnotation(listener.Mark{})))
func Nested[T any](p a.Point) { Read[T](p) }
func Shadow(p a.Point) { type Local struct{}; Read[Local](p) }
`)
	writeOverlayFile(t, filepath.Join(dir, "other/other.go"), `package other
import ("context"; a "github.com/hyperf/hf/aop")
type ID struct{}
func Extra(_ context.Context, p a.Point) error { return p.Proceed() }
`)
	for _, tc := range []struct{ name, call, want string }{
		{"local", "ext.Top(p)", "cannot defer Log"},
		{"imported", "ext.Forward(p)", "cannot defer Record"},
		{"exact", "ext.Read[ext.Local](p)", "cannot verify helper body"},
		{"nestedAlias", "ext.Read[map[string][]*ext.Box[Another]](p)", "cannot verify helper body"},
		{"shadow", "ext.Shadow(p)", ""},
		{"forwarded", "ext.Nested[ext.Local](p)", "cannot defer Read"},
		{"metadata", "ext.Metadata(p); defer ext.Read[ext.Info](p); defer ext.Nested[int](p)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeOverlayFile(t, filepath.Join(dir, "app/app.go"), `package app
import ("context"; a "github.com/hyperf/hf/aop"; "sample/ext"; "sample/other")
type Another = ext.Local
func trace(_ context.Context,p a.Point) error { defer `+tc.call+`; return p.Proceed() }
func Run() {}
var _ = a.Require(a.Weave(Run, a.WithAspect(a.Func(trace), a.Func(other.Extra))))
`)
			plans, err := inspectPlans(dir, nil, "./app")
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(plans) != 1 {
				t.Fatalf("expected an app plan, got %d", len(plans))
			}
			deps := plans[0].deps
			// ext re-exports other.ID and was already checked as an intermediate
			// package in the caller's advice graph. Its type identity must survive.
			src := deps.source["sample/ext"]
			if src == nil || src.advice != nil || deps.source["sample/other"] == nil {
				t.Fatal("resolving the helper changed the caller's advice sources")
			}
			if deps.helpers["sample/ext"] == nil {
				t.Fatal("helper analysis was not cached")
			}
		})
	}
}

func TestDeferredHelperExternalBinding(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	mod := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(mod)
	if err != nil {
		t.Fatal(err)
	}
	writeOverlayFile(t, mod, string(data)+`require example.org/observer v0.0.0
replace example.org/observer => ./observer
`)
	writeOverlayFile(t, filepath.Join(dir, "observer/go.mod"), "module example.org/observer\ngo 1.26.0\n")
	writeOverlayFile(t, filepath.Join(dir, "observer/log.go"), `package observer
import ("context"; a "github.com/hyperf/hf/aop")
type Mark struct{}
func audit(_ context.Context, p a.Point) error { return p.Proceed() }
var _ = a.OnAnnotation[Mark](a.Func(audit))
func Top(p a.Point) { Log(p) }
//hyperf:annotation Mark
func Log(p a.Point) { _ = p.Meta() }
func Read[T any](p a.Point) { _ = p.Meta() }
`)
	writeOverlayFile(t, filepath.Join(dir, "app.go"), `package sample
import ("context"; a "github.com/hyperf/hf/aop"; "example.org/observer")
type Alias = observer.Mark
func trace(_ context.Context, p a.Point) error {
	defer observer.Top(p)
	defer observer.Read[*Alias](p)
	return p.Proceed()
}
func Run() {}
var _ = a.Require(a.Weave(Run, a.WithAspect(a.Func(trace))))
`)
	// A dependency's own annotation is inactive until the application binds it.
	if _, err := inspectPlans(dir, nil, "."); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ target, want string }{
		{"observer.Log", "cannot defer Log"},
		{"observer.Read[*observer.Mark]", "cannot verify helper body"},
	} {
		writeOverlayFile(t, filepath.Join(dir, "bind_observer.go"), `package sample
import (a "github.com/hyperf/hf/aop"; "example.org/observer")
var _ = a.Require(a.Weave(`+tc.target+`, a.WithAnnotation(observer.Mark{})))
`)
		if _, err := inspectPlans(dir, nil, "."); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("external binding on %s: want %q, got %v", tc.target, tc.want, err)
		}
	}
}
