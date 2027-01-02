package aopcompiler

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCrossReexportedTypeArguments(t *testing.T) {
	dir := crossAliasModule(t, "type User = Item\n")
	writeOverlayFile(t, filepath.Join(dir, "facade/facade.go"), `package facade
import "sample/svc"
type User = svc.Item
type Group = []User
`)
	writeOverlayFile(t, filepath.Join(dir, "public/public.go"), `package public
type hidden struct{}
type Token = hidden
`)
	writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("fmt"; "sample/asp"; "sample/svc"; "sample/facade"; "sample/public"; "github.com/hyperf/hf/aop")
type Local = facade.User
var _ = aop.Require(
	aop.Weave(svc.Echo[facade.User], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[*Local], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[facade.Group], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[public.Token], aop.WithAspect(aop.Func(asp.Wrap))),
	aop.Weave(svc.Echo[struct{facade.User}], aop.WithAspect(aop.Func(asp.Wrap))),
)
func main() {
	fmt.Println(svc.Echo(Local{}), svc.Echo(0))
	fmt.Println(svc.Echo(&facade.User{}), svc.Echo((*int)(nil)))
	fmt.Println(svc.Echo([]svc.Item{}), svc.Echo([]int{}))
	fmt.Println(svc.Echo(public.Token{}), svc.Echo(struct{}{}))
	fmt.Println(svc.Echo(struct{facade.User}{}), svc.Echo(struct{svc.Item}{}))
}
`)
	runCrossAliases(t, dir, strings.TrimSpace(strings.Repeat("woven plain\n", 5)))
}

func TestCrossReexportedEmbeddedNameUnavailable(t *testing.T) {
	dir := crossAliasModule(t, "")
	writeOverlayFile(t, filepath.Join(dir, "facade/facade.go"), `package facade
import "sample/svc"
type User = svc.Item
`)
	writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/asp"; "sample/svc"; "sample/facade"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(svc.Echo[struct{facade.User}], aop.WithAspect(aop.Func(asp.Wrap))))
func main() {}
`)
	o, err := NewOverlay(dir, nil, ".")
	if o != nil {
		o.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "main.go:3") || !strings.Contains(err.Error(), "cannot preserve embedded field User") {
		t.Fatalf("expected embedded field diagnostic at binding, got %v", err)
	}
}
