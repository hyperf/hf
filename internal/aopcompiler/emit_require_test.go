package aopcompiler

import (
	"go/ast"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestEmitTypedRequireAtFileEnd(t *testing.T) {
	const input = sample + `
type Token = struct{}
func Two() {}
func Three() {}
var _ any = a.Require(a.Weave(Two, a.WithAspect(a.Func(Trace))))
var _ Token = a.Require(a.Weave(Three, a.WithAspect(a.Func(Trace))))
`
	src := &source{path: "sample.go", data: []byte(input)}
	u := &unit{fset: token.NewFileSet(), files: []*source{src}}
	deps, err := imports(u.fset, importConfig(t))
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

	// Force the trailing typed declaration to be rewritten first. Its new
	// function literal has no source position, so File.End is no longer a
	// reliable way to tell which remaining declarations belong to the file.
	last := src.syntax.Decls[len(src.syntax.Decls)-1].(*ast.GenDecl).Specs[0].(*ast.ValueSpec)
	rest := u.required
	u.required = map[*ast.ValueSpec][]*ast.CallExpr{last: rest[last]}
	delete(rest, last)
	dir := t.TempDir()
	args := []string{src.path}
	if err := u.emit(dir, &args, nil, false); err != nil {
		t.Fatal(err)
	}
	u.required = rest
	args = []string{src.path}
	if err := u.emit(dir, &args, targets, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if strings.Contains(out, "a.Require(") || strings.Count(out, "a.Weave(") != 3 ||
		!strings.Contains(out, "func(Token)") || !strings.Contains(out, "func(any)") {
		t.Fatalf("incomplete Require rewrite:\n%s", out)
	}
}
