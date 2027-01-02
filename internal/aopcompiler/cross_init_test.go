package aopcompiler

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCrossInitializerTargetState(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "store/store.go"), `package store
var Label string
func init() { Label = "configured" }
func Read() string { return Label }
func Run() string { return "plain" }
const Constant = "static"
`)
	writeOverlayFile(t, filepath.Join(dir, "policy/policy.go"), `package policy
import ("context"; "github.com/hyperf/hf/aop")
type Note struct{ Label string }
type Guard struct{ Label string }
func New(s string) Guard { return Guard{s} }
func From(f func() string) Guard { return Guard{f()} }
func (g Guard) Process(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	for _, c := range []struct{ option, want string }{
		{"WithAspect(policy.New(store.Label))", "Label"},
		{"WithAspect(policy.New(store.Read()))", "Read"},
		{"WithAspect(policy.From(func() string { return store.Label }))", "Label"},
		{"WithAspect(policy.From(store.Read))", "Read"},
		{"WithAspect(policy.New(func() string { return store.Label }()))", "Label"},
		{"WithAnnotation(policy.Note{Label: store.Label})", "Label"},
		{"WithAnnotation(func() policy.Note { return policy.Note{Label: store.Label} })", ""},
		{"WithAspect(policy.New(store.Constant))", ""},
		{"WithAspect(policy.Guard{Label: store.Constant})", ""},
	} {
		t.Run(c.option, func(t *testing.T) {
			writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("sample/store"; "sample/policy"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(store.Run, aop.`+c.option+`)
func main() {}
`)
			o, err := NewOverlay(dir, nil, ".")
			if o != nil {
				o.Close()
			}
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "main.go:3") || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "before init") {
				t.Fatalf("expected source-level diagnostic about %s before init, got %v", c.want, err)
			}
		})
	}
}
