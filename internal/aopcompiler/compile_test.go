package aopcompiler

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func importConfig(t *testing.T) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-export", "-f", "packagefile {{.ImportPath}}={{.Export}}", "context", RuntimePath, internalRuntimePath)
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "importcfg")
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// go list -export supplies go/types data. Starting in Go 1.28 the
// compiler itself requires separate, private archives. Build those only
// for tests that invoke go tool compile, without depending on cache paths.
func compilerConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var cfg strings.Builder
	for _, path := range []string{"context", RuntimePath} {
		file := filepath.Join(dir, filepath.Base(path)+".a")
		args := []string{"build", "-o", file}
		if path == RuntimePath {
			// As in a real HF build, only the compiler sees the bridge.
			src := filepath.Join(dir, "facade.go")
			writeOverlayFile(t, src, string(facade))
			target, err := filepath.Abs("../../aop/hf_facade.go")
			if err != nil {
				t.Fatal(err)
			}
			overlay := Overlay{tmp: dir, Replace: map[string]string{target: src}}
			args, err = overlay.Flags(args)
			if err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), "go", append(args, path)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", path, err, out)
		}
		cfg.WriteString("packagefile " + path + "=" + file + "\n")
	}
	file := filepath.Join(dir, "importcfg")
	if err := os.WriteFile(file, []byte(cfg.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

const sample = `package sample
import ("context"; a "github.com/hyperf/hf/aop")
func Trace(_ context.Context,p a.Point)error{return p.Proceed()}
func Run(s string) string {return s}
var _ = a.Require(a.Weave(Run,a.WithAspect(a.Func(Trace))))
`

func TestCompilePackageWithGoSuffix(t *testing.T) {
	src := filepath.Join(t.TempDir(), "input.go")
	writeOverlayFile(t, src, "package client\n")
	args := []string{"-p", "example.org/client.go", "-pack", src}
	if err := CompileDependency(args, func([]string) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestShadowedSignatureBuiltins(t *testing.T) {
	cfg := compilerConfig(t)
	for _, body := range []string{
		"type string int;type byte=string;func Run(x string,y byte)(string,byte){return x,y}",
		"func Run(c interface{ Close() error })error{return c.Close()}",
		`import u "unsafe"; var unsafe=1;func Run(p u.Pointer)[]u.Pointer{return []u.Pointer{p}}`,
	} {
		code := strings.Replace(sample, "func Run(s string) string {return s}", "", 1)
		code = strings.Replace(code, "func Trace", body+"\nfunc Trace", 1)
		src := filepath.Join(t.TempDir(), "input.go")
		if err := os.WriteFile(src, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
		err := Compile("sample", moduleRoot(t, src), []string{"-importcfg", cfg, src}, func(args []string) error {
			cmd := exec.CommandContext(t.Context(), "go", append([]string{"tool", "compile", "-o", filepath.Join(t.TempDir(), "sample.a")}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "shadow.go", `package sample
type Box[T interface{}] struct{}
type AliasBox[T interface{}] = Box[T]
var error = 1
var int = 2
var any = 3
var byte = 4
var unsafe = 5
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{}).Check("sample", fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := &unit{fset: fset, pkg: pkg}
	box := pkg.Scope().Lookup("Box").Type().(*types.Named)
	boxInt, err := types.Instantiate(nil, box, []types.Type{types.Typ[types.Int]}, false)
	if err != nil {
		t.Fatal(err)
	}
	aliasBox := pkg.Scope().Lookup("AliasBox").Type().(*types.Alias)
	aliasBoxInt, err := types.Instantiate(nil, aliasBox, []types.Type{types.Typ[types.Int]}, false)
	if err != nil {
		t.Fatal(err)
	}
	errType := types.Universe.Lookup("error").Type()
	closeSig := types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(0, nil, "", errType)), false)
	ifaceMethod := types.NewInterfaceType([]*types.Func{types.NewFunc(0, pkg, "Close", closeSig)}, nil)
	ifaceMethod.Complete()
	ifaceEmbedded := types.NewInterfaceType(nil, []types.Type{errType})
	ifaceEmbedded.Complete()
	structField := types.NewStruct([]*types.Var{types.NewField(0, pkg, "n", types.Typ[types.Int], false)}, nil)
	for _, tc := range []struct {
		name string
		typ  types.Type
		want string
	}{
		{"error", errType, "shadows predeclared error"},
		{"any", types.Universe.Lookup("any").Type(), "shadows predeclared any"},
		{"byte slice", types.NewSlice(types.Universe.Lookup("byte").Type()), "shadows predeclared byte"},
		{"generic named arg", boxInt, "shadows predeclared int"},
		{"generic alias arg", aliasBoxInt, "shadows predeclared int"},
		{"struct field", structField, "shadows predeclared int"},
		{"unnamed interface method", ifaceMethod, "shadows predeclared error"},
		{"unnamed interface embedded", ifaceEmbedded, "shadows predeclared error"},
		{"map value", types.NewMap(types.Typ[types.String], types.Typ[types.Int]), "shadows predeclared int"},
		{"func result", closeSig, "shadows predeclared error"},
		{"unsafe pointer", types.Typ[types.UnsafePointer], ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := u.checkEmittedType(tc.typ)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func badSource(t *testing.T, cfg, data string, want ...string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "bad.go")
	if err := os.WriteFile(src, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	err := Compile("sample", moduleRoot(t, src), []string{"-importcfg", cfg, src}, func([]string) error {
		t.Fatal("compiler received invalid bindings")
		return nil
	})
	for _, fragment := range append(want, "bad.go:") {
		if err == nil || !strings.Contains(err.Error(), fragment) {
			t.Fatalf("want %q, got %v\n%s", fragment, err, data)
		}
	}
}

func moduleRoot(t *testing.T, src string) string {
	t.Helper()
	root := filepath.Dir(src)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWorkspaceOwnership(t *testing.T) {
	parent := moduleRoot(t, filepath.Join(t.TempDir(), "input.go"))
	child := filepath.Join(parent, "app")
	sub := filepath.Join(child, "modules")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	moduleRoot(t, filepath.Join(child, "input.go"))
	if OwnsDir(parent, sub) || OwnsDir(child, parent) || !OwnsDir(child, sub) {
		t.Fatal("workspace modules must own only their own targets")
	}
	// A hidden directory can be named explicitly even though ./... skips it.
	hidden := filepath.Join(child, ".hidden")
	if err := os.Mkdir(hidden, 0755); err != nil {
		t.Fatal(err)
	}
	if !OwnsDir(child, hidden) || OwnsDir(parent, hidden) {
		t.Fatal("explicit hidden packages must use the nearest go.mod")
	}
}

func TestMalformedSnapshot(t *testing.T) {
	badSource(t, "", "package sample\n//hyperf:aop:generated:begin\n", "malformed AOP snapshot")
}

func TestHashModuleScope(t *testing.T) {
	const module = "example.org/app"
	root := t.TempDir()
	writeFile := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scopeOf := func(dir string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := HashModuleScope(&buf, module, dir, filepath.Join(dir, "go.mod")); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	var missing bytes.Buffer
	if err := HashModuleScope(&missing, module, root, filepath.Join(root, "go.mod")); err == nil {
		t.Fatal("expected error when root go.mod is missing")
	}

	writeFile(root, "go.mod", "module example.org/app\n\ngo 1.26.0\n")
	base := scopeOf(root)
	if base != "" {
		t.Fatalf("expected empty scope without nested modules, got %q", base)
	}

	writeFile(root, "go.mod", "module example.org/app\n\ngo 1.26.0\n\n// example.org/app/commented\nrequire example.org/other v1.0.0\nreplace example.org/other => ../other\n")
	if got := scopeOf(root); got != base {
		t.Fatalf("unrelated go.mod edit changed scope: %q != %q", got, base)
	}

	writeFile(root, "go.mod", "module example.org/app\n\ngo 1.26.0\n\nrequire example.org/app/ext v0.0.0\nreplace example.org/app/ext => ../ext\n")
	writeFile(root, "alt.mod", "module example.org/app\ngo 1.26.0\n")
	var alt bytes.Buffer
	if err := HashModuleScope(&alt, module, root, filepath.Join(root, "alt.mod")); err != nil || alt.String() != base {
		t.Fatalf("alternate module scope = %q, %v", alt.String(), err)
	}
	withSelfReplace := scopeOf(root)
	if withSelfReplace == base || !strings.Contains(withSelfReplace, "replace example.org/app/ext => ../ext") {
		t.Fatalf("expected self-prefixed replace in scope, got %q", withSelfReplace)
	}
	writeFile(root, "go.mod", "module example.org/app\n\ngo 1.26.0\n")

	for _, dir := range []string{".hidden", "vendor/ext", "node_modules/pkg"} {
		full := filepath.Join(root, dir)
		if err := os.MkdirAll(full, 0700); err != nil {
			t.Fatal(err)
		}
		writeFile(full, "go.mod", "module example.org/ignored\n")
	}
	if got := scopeOf(root); got != base {
		t.Fatalf("ignored directories changed scope: %q != %q", got, base)
	}

	for _, name := range []string{"zeta", "alpha"} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(full, 0700); err != nil {
			t.Fatal(err)
		}
		writeFile(full, "go.mod", "module example.org/app/"+name+"\n")
	}
	wantSiblings := "submod:5:alpha\nsubmod:4:zeta\n"
	if got := scopeOf(root); got != wantSiblings {
		t.Fatalf("want %q, got %q", wantSiblings, got)
	}

	if err := os.MkdirAll(filepath.Join(root, "fakesub", "go.mod"), 0700); err != nil {
		t.Fatal(err)
	}
	realDeep := filepath.Join(root, "fakesub", "real")
	if err := os.MkdirAll(realDeep, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(realDeep, "go.mod", "module example.org/app/fakesub/real\n")
	withFakeDir := scopeOf(root)
	if !strings.Contains(withFakeDir, "submod:12:fakesub/real\n") || strings.Contains(withFakeDir, "submod:7:fakesub\n") {
		t.Fatalf("directory named go.mod mishandled: %q", withFakeDir)
	}

	deep := filepath.Join(root, "alpha", "deep")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(deep, "go.mod", "module example.org/app/alpha/deep\n")
	if got := scopeOf(root); got != withFakeDir {
		t.Fatalf("nested module under alpha changed root scope: %q != %q", got, withFakeDir)
	}

	if err := os.Remove(filepath.Join(root, "alpha", "go.mod")); err != nil {
		t.Fatal(err)
	}
	if got := scopeOf(root); !strings.Contains(got, "submod:10:alpha/deep\n") {
		t.Fatalf("expected alpha/deep submodule after removing alpha/go.mod, got %q", got)
	}

	if runtime.GOOS != "windows" {
		ext := t.TempDir()
		writeFile(ext, "go.mod", "module example.org/app/linked\n")
		if err := os.Symlink(ext, filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "go.mod"), filepath.Join(root, "filelink")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "nonexistent"), filepath.Join(root, "dangling")); err != nil {
			t.Fatal(err)
		}
		withLink := scopeOf(root)
		if !strings.Contains(withLink, "submod:6:linked\n") {
			t.Fatalf("expected symlinked submodule in scope, got %q", withLink)
		}
		symRoot := filepath.Join(t.TempDir(), "rootlink")
		if err := os.Symlink(root, symRoot); err != nil {
			t.Fatal(err)
		}
		if got := scopeOf(symRoot); got != withLink {
			t.Fatalf("symlinked root produced different scope:\ngot:  %q\nwant: %q", got, withLink)
		}
	}
}

func TestHasUsageAndOverlayOwnership(t *testing.T) {
	root := t.TempDir()
	writeFile := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return full
	}
	writeFile("go.mod", "module example.org/app\n\ngo 1.26.0\n")
	writeFile("testdata/fixture.go", "package fixture\n//hyperf:before X\nfunc F(){}\n")
	writeFile("_ignored/a.go", "package ignored\n//hyperf:aspect X\nfunc F(){}\n")
	writeFile("submod/go.mod", "module example.org/app/submod\n")
	writeFile("submod/a.go", "package submod\n//hyperf:before X\nfunc F(){}\n")
	writeFile("pkg/a_test.go", "package pkg\n//hyperf:before X\nfunc F(){}\n")

	checkUsage := func(tests, want bool) {
		t.Helper()
		o, err := BuildOverlay(root, nil, []string{"./..."}, tests)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		if o.UsesAOP != want {
			t.Fatalf("tests=%t: UsesAOP = %t, want %t", tests, o.UsesAOP, want)
		}
	}
	checkUsage(false, false)
	checkUsage(true, true)
	writeFile("pkg/real.go", "package pkg\n//hyperf:before X\nfunc Real(){}\n")
	checkUsage(false, true)

	// An overlaid temp file sorting before a local Go file must not cause
	// Compile to skip weaving even when the overlaid file contains "Bind".
	overlayDir := t.TempDir()
	overlayFile := filepath.Join(overlayDir, "000_hf_app_help.go")
	if err := os.WriteFile(overlayFile, []byte("package sample\nconst helpSummary = \"Bind routes\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	localSrc := writeFile("main.go", sample)
	woven := false
	err := Compile("sample", root, []string{"-importcfg", importConfig(t), overlayFile, localSrc}, func(args []string) error {
		for _, arg := range args {
			if filepath.Base(arg) == "hf_entries.go" {
				woven = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Compile with leading overlay file failed: %v", err)
	}
	if !woven {
		t.Fatal("leading overlay file caused Compile to skip weaving")
	}

	// InspectDir rejects unknown commands upfront.
	if _, err := InspectDir(root, "bogus", "./...", "Run"); err == nil || !strings.Contains(err.Error(), "unsupported inspect command") {
		t.Fatalf("expected unsupported inspect command error, got %v", err)
	}
}

func TestImportcfgHas(t *testing.T) {
	cfg := []byte(`
importmap github.com/hyperf/hf/aop/internal/runtime=github.com/hyperf/hf/aop/internal/runtime [sample.test]
packagefile github.com/hyperf/hf/aop/internal/runtime [sample.test]=/tmp/rt.a
packagefile example.com/other/github.com/hyperf/hf/aop=/tmp/other.a
`)
	if !importcfgHas(cfg, internalRuntimePath) {
		t.Fatal("expected importcfgHas to match importmap entry for internal runtime")
	}
	if importcfgHas(cfg, RuntimePath) {
		t.Fatal("expected importcfgHas not to match suffix of unrelated package path")
	}
}

func testModule(t *testing.T, dir string) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	data := "module sample\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\nreplace github.com/hyperf/hf => " + strconv.Quote(filepath.ToSlash(root)) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
