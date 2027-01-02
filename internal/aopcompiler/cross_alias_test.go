package aopcompiler

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func crossAliasModule(t *testing.T, target string) string {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Wrap(_ context.Context, p aop.Point) error { aop.SetValue(p, "woven"); return nil }
`)
	writeOverlayFile(t, filepath.Join(dir, "svc/svc.go"), `package svc
type Item struct{}
func Echo[T any](v T) string { return "plain" }
`+target)
	return dir
}

func runCrossAliases(t *testing.T, dir, want string) {
	t.Helper()
	hf := filepath.Join(t.TempDir(), "hf.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "./cmd/hf")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build hf: %v\n%s", err, out)
	}
	cmd := exec.CommandContext(t.Context(), hf, "go", "run", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("hf go run: %v\ngot %q, want %q", err, out, want)
	}
}

func TestCrossEmbeddedAliasIdentity(t *testing.T) {
	dir := crossAliasModule(t, `type User = Item
type Row[T any] struct{ Value T }
type Entry[T any] = Row[T]
`)
	writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("fmt"; "sample/asp"; "sample/svc"; "github.com/hyperf/hf/aop")
type User = svc.Item
type Other = User
type Entry[T any] = svc.Row[T]
type Nested = struct{ Value []struct{ *User } }
var _ = aop.Require(
	aop.Weave(svc.Echo[struct{User}], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[struct{*User}], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[Nested], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[struct{Entry[int]}], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[Other], aop.WithAspect(aop.Func(asp.Wrap))),
)
func main() {
	fmt.Println(svc.Echo(struct{User}{}), svc.Echo(struct{svc.Item}{}))
	fmt.Println(svc.Echo(struct{*User}{}), svc.Echo(struct{*svc.Item}{}))
	fmt.Println(svc.Echo(Nested{}), svc.Echo(struct{Value []struct{*svc.Item}}{}))
	fmt.Println(svc.Echo(struct{Entry[int]}{}), svc.Echo(struct{svc.Row[int]}{}))
	fmt.Println(svc.Echo(Other{}), svc.Echo(0))
}
`)
	runCrossAliases(t, dir, strings.TrimSpace(strings.Repeat("woven plain\n", 5)))
}

func TestCrossEmbeddedAliasUnavailable(t *testing.T) {
	for _, tc := range []struct{ name, target, arg string }{
		{"missing", "", "struct{User}"},
		{"different", "type User int\n", "struct{*User}"},
		{"nested", "", "Nested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := crossAliasModule(t, tc.target)
			writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/asp"; "sample/svc"; "github.com/hyperf/hf/aop")
type User = svc.Item
type Nested = struct{ Value []struct{User} }
var _ = aop.Require(aop.Weave(svc.Echo[`+tc.arg+`], aop.WithAspect(aop.Func(asp.Wrap))))
func main() {}
`)
			o, err := NewOverlay(dir, nil, ".")
			if o != nil {
				o.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "main.go:5") || !strings.Contains(err.Error(), "cannot preserve embedded field User") {
				t.Fatalf("expected embedded field diagnostic at binding, got %v", err)
			}
		})
	}
}
