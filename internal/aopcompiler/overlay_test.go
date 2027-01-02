package aopcompiler

import (
	"bytes"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

func writeOverlayFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRejectLegacyDotHFAOPBindings(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	for _, path := range []string{".hf/aop/example.org/app/bind.go", ".hf/aop"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			testModule(t, dir)
			writeOverlayFile(t, filepath.Join(dir, "main.go"), "package sample\n")
			full := filepath.Join(dir, path)
			if strings.HasSuffix(path, ".go") {
				writeOverlayFile(t, full, "package app\n")
			} else {
				if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), full); err != nil {
					t.Fatal(err)
				}
			}
			for _, flags := range [][]string{nil, {"-overlay=ready.json"}} {
				_, err := NewOverlay(dir, flags, ".")
				if err == nil || !strings.Contains(err.Error(), ".hf/aop") || !strings.Contains(err.Error(), "aop.Match(...).In") {
					t.Fatalf("flags=%v: expected legacy .hf/aop error, got %v", flags, err)
				}
			}
		})
	}
}

func TestOverlayModuleFile(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-tags=dev '-modfile=env file.mod'")
	dir := t.TempDir()
	for _, file := range []string{"go.mod", "env file.mod", "flag.mod"} {
		writeOverlayFile(t, filepath.Join(dir, file), "module sample\ngo 1.26.0\n")
	}
	writeOverlayFile(t, filepath.Join(dir, "main.go"), "package sample\n")
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{nil, "env file.mod"},
		{[]string{"-modfile=flag.mod"}, "flag.mod"},
	} {
		o, err := NewOverlay(dir, tc.flags, ".")
		if err != nil {
			t.Fatal(err)
		}
		o.Close()
		if o.ModFile != filepath.Join(dir, tc.want) {
			t.Errorf("%v: selected %q, want %q", tc.flags, o.ModFile, tc.want)
		}
	}
}

func TestOverlayToolchainContext(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-tags=enabled")
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	t.Setenv("GOAMD64", "v3")
	t.Setenv("CGO_ENABLED", "0")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(dir, "sub/sub.go"), "package sub\nfunc Run() {}\n")
	writeOverlayFile(t, filepath.Join(dir, "main.go"), "package sample\nimport _ \"sample/sub\"\n")
	cmd := exec.CommandContext(t.Context(), "go", "env", "GOVERSION")
	cmd.Dir = dir
	active, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	const common = "//go:build linux && amd64.v3 && !cgo && enabled && "
	v := strings.TrimSpace(string(active))
	modern := version.Compare(v, "go1.27") >= 0
	for tag, want := range map[string]bool{"go1.27": modern, "!go1.27": !modern} {
		writeOverlayFile(t, filepath.Join(dir, "bind.go"), common+tag+`

package sample
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Run, aop.WithAspect(aop.Func(asp.Trace)))
`)
		o, err := NewOverlay(dir, nil, ".")
		if err != nil {
			t.Fatal(err)
		}
		o.Close()
		if (len(o.Targets()) == 1) != want {
			t.Fatalf("go version %s: %s selected %v", v, tag, o.Targets())
		}
	}
}

func TestOverlayRaceOverrides(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(dir, "sub/sub.go"), "package sub\nfunc Run() {}\n")
	writeOverlayFile(t, filepath.Join(dir, "main.go"), "package sample\nimport _ \"sample/sub\"\n")
	writeOverlayFile(t, filepath.Join(dir, "bind.go"), `//go:build !race

package sample
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Run, aop.WithAspect(aop.Func(asp.Trace)))
`)
	for _, tc := range []struct {
		defaults, flags string
		active          bool
	}{
		{"-race", "-race=false", true},
		{"", "-race -race=false", true},
		{"-race", "--race=0", true},
		{"", "-race=FALSE", true},
		{"-race=false", "-race", false},
		{"", "-race=0 -race=1", false},
	} {
		t.Setenv("GOFLAGS", tc.defaults)
		o, err := NewOverlay(dir, strings.Fields(tc.flags), ".")
		if err != nil {
			t.Fatal(err)
		}
		o.Close()
		if (len(o.Targets()) > 0) != tc.active {
			t.Errorf("GOFLAGS=%q %s: targets %v, want active=%t", tc.defaults, tc.flags, o.Targets(), tc.active)
		}
	}
}

func TestOverlayTargets(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	testModule(t, dir)
	writeOverlayFile(t, filepath.Join(dir, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(dir, "sub/sub.go"), "package sub\nfunc Run() {}\n")
	writeOverlayFile(t, filepath.Join(dir, "main.go"), "package sample\nimport _ \"sample/sub\"\n")
	writeOverlayFile(t, filepath.Join(dir, "bind.go"), `//go:build enabled

package sample
import ("sample/asp"; "sample/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Run, aop.WithAspect(aop.Func(asp.Trace)))
`)
	o, err := NewOverlay(dir, nil, ".")
	if err != nil {
		t.Fatal(err)
	}
	o.Close()
	if len(o.Replace) != 0 {
		t.Fatalf("inactive binding: %v", o.Replace)
	}
	flags := []string{"-tags", "enabled"}
	o, err = NewOverlay(dir, flags, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if !slices.Equal(o.Targets(), []string{"sample/sub"}) || len(o.Replace) != 1 {
		t.Fatalf("overlay %v, targets %v", o.Replace, o.Targets())
	}
	t.Run("GOFLAGS overlay conflict", func(t *testing.T) {
		file := filepath.Join(dir, "overlay.json")
		writeOverlayFile(t, file, "{}")
		t.Setenv("GOFLAGS", "-overlay="+file+" -tags=enabled")
		if _, err := NewOverlay(dir, nil, "."); err == nil || !strings.Contains(err.Error(), "-overlay") {
			t.Fatalf("GOFLAGS overlay conflict: %v", err)
		}
	})
	file := filepath.Join(dir, "sub", virtualBinding)
	writeOverlayFile(t, file, "package sub")
	if _, err := NewOverlay(dir, flags, "."); err == nil || !strings.Contains(err.Error(), virtualBinding) {
		t.Fatalf("missing overlay collision: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"fmt", RuntimePath, internalRuntimePath, RuntimePath + "/aoptest"} {
		writeOverlayFile(t, filepath.Join(dir, "bad.go"), `package sample
import ("fmt"; "sample/asp"; "github.com/hyperf/hf/aop")
var _ = fmt.Sprint
var _ = aop.Weave(aop.Match("Sprint").In("`+path+`"), aop.WithAspect(aop.Func(asp.Trace)))
`)
		if _, err := NewOverlay(dir, nil, "."); err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("unsupported %s: %v", path, err)
		}
		if err := os.Remove(filepath.Join(dir, "bad.go")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVersionedOverlay(t *testing.T) {
	if testing.Short() {
		t.Skip("local module proxy")
	}
	t.Run("module", func(t *testing.T) { testVersionedOverlay(t, "example.org/lib", false) })
	t.Run("legacy", func(t *testing.T) { testVersionedOverlay(t, "example.org/lib", true) })
	t.Run("legacy replacement", func(t *testing.T) { testVersionedOverlay(t, "example.org/fork", true) })
}

func TestSymlinkedCache(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	cache := filepath.Join(dir, "modules")
	link := filepath.Join(dir, "alias")
	dep := filepath.Join(cache, "example.org/lib@v1.0.0")
	writeOverlayFile(t, filepath.Join(dep, "go.mod"), "module example.org/lib\ngo 1.26.0\n")
	writeOverlayFile(t, filepath.Join(dep, "lib.go"), "package lib\nfunc Run() {}\n")
	if err := os.Symlink(cache, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("GOMODCACHE", link)
	testModule(t, dir)
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeOverlayFile(t, filepath.Join(dir, "go.mod"), string(mod)+
		"require example.org/lib v1.0.0\nreplace example.org/lib => ./modules/example.org/lib@v1.0.0\n")
	writeOverlayFile(t, filepath.Join(dir, "main.go"), `package main
import ("example.org/lib"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(lib.Run, aop.WithPriority(1))
`)
	o, err := NewOverlay(dir, nil, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if o.original["example.org/lib"] != dep || o.Replace[filepath.Join(dep, virtualBinding)] != "" {
		t.Fatalf("expected isolated copy of %s, got %v", dep, o.Replace)
	}
}

func testVersionedOverlay(t *testing.T, path string, legacy bool) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	proxy := filepath.Join(dir, "proxy")
	goCmd := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = app
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Old releases have a .mod on the proxy but no go.mod in the source zip.
	prefix := filepath.Join(proxy, path, "@v", "v1.0.0")
	mod := "module " + path + "\n"
	writeOverlayFile(t, prefix+".mod", mod)
	writeOverlayFile(t, prefix+".info", `{"Version":"v1.0.0","Time":"2020-01-01T00:00:00Z"}`)
	src := filepath.Join(dir, "src")
	writeOverlayFile(t, filepath.Join(src, "lib.go"), "package lib\nfunc Run() {}\n")
	if !legacy {
		writeOverlayFile(t, filepath.Join(src, "go.mod"), mod)
	}
	var buf bytes.Buffer
	if err := zip.CreateFromDir(&buf, module.Version{Path: path, Version: "v1.0.0"}, src); err != nil {
		t.Fatal(err)
	}
	writeOverlayFile(t, prefix+".zip", buf.String())
	t.Setenv("GOPROXY", "file://"+filepath.ToSlash(proxy))
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOMODCACHE", filepath.Join(dir, "modcache"))
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	gomod := "module example.org/app\ngo 1.26.0\nrequire (\n\texample.org/lib v1.0.0\n\tgithub.com/hyperf/hf v0.0.0\n)\nreplace github.com/hyperf/hf => " + strconv.Quote(filepath.ToSlash(root)) + "\n"
	if path != "example.org/lib" {
		gomod += "replace example.org/lib v1.0.0 => " + path + " v1.0.0\n"
	}
	writeOverlayFile(t, filepath.Join(app, "go.mod"), gomod)
	writeOverlayFile(t, filepath.Join(app, "asp/asp.go"), `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(app, "main.go"), `package main
import ("example.org/app/asp"; "example.org/lib"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(lib.Run, aop.WithAspect(aop.Func(asp.Trace)))
func main() { lib.Run() }
`)
	// Isolate the HF module cache while reusing Go's standard library archives.
	t.Setenv("GOCACHE", goCmd("env", "GOCACHE"))
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, dir)
	}
	goCmd("mod", "download", "example.org/lib")
	orig := goCmd("list", "-f", "{{.Dir}}", "example.org/lib")
	// Go makes extracted modules read-only. Allow TempDir to remove our fixture.
	t.Cleanup(func() {
		if err := os.Chmod(filepath.Join(dir, "modcache", path+"@v1.0.0"), 0700); err != nil {
			t.Error(err)
		}
	})
	work := filepath.Join(dir, "go.work")
	workspace := "go 1.26.0\nuse ./app\n"
	if path != "example.org/lib" {
		workspace += "replace example.org/lib v1.0.0 => " + path + " v1.0.0\n"
	}
	writeOverlayFile(t, work, workspace)
	for _, mode := range []string{"off", work} {
		t.Setenv("GOWORK", mode)
		if mode == "off" {
			if _, err := NewOverlay(app, []string{"-modfile=go.mod"}, "."); err == nil || !strings.Contains(err.Error(), "-modfile") {
				t.Fatalf("missing module file conflict: %v", err)
			}
			writeOverlayFile(t, filepath.Join(app, "env file.mod"), gomod)
			sum, err := os.ReadFile(filepath.Join(app, "go.sum"))
			if err != nil {
				t.Fatal(err)
			}
			writeOverlayFile(t, filepath.Join(app, "env file.sum"), string(sum))
			t.Setenv("GOFLAGS", "'-modfile=env file.mod'")
			if o, err := NewOverlay(app, nil, "."); err == nil || !strings.Contains(err.Error(), "cannot combine cached module targets with -modfile") {
				if o != nil {
					o.Close()
				}
				t.Fatalf("quoted GOFLAGS: %v", err)
			}
			t.Setenv("GOFLAGS", "")
		}
		o, err := NewOverlay(app, nil, ".")
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		if o.original["example.org/lib"] != orig {
			t.Fatalf("source %v, want %s", o.original, orig)
		}
		flags, err := o.Flags(nil)
		if err != nil {
			t.Fatal(err)
		}
		got := goCmd("list", flags[0], "-f", "{{.Dir}} {{.GoFiles}}", "example.org/lib")
		if legacy {
			dst := goCmd("list", flags[0], "-f", "{{.Dir}}", "example.org/lib")
			for _, r := range []string{orig, dst} {
				if _, err := os.Stat(filepath.Join(r, "go.mod")); !os.IsNotExist(err) {
					t.Fatalf("wrote a go.mod into %s: %v", r, err)
				}
			}
		}
		if strings.Contains(got, orig) || !strings.Contains(got, virtualBinding) || strings.Contains(got, virtualRuntime) {
			t.Errorf("GOWORK=%s: %s", mode, got)
		}
		if got := goCmd("list", "-f", "{{.Dir}}", "example.org/lib"); got != orig {
			t.Fatalf("changed original module: %s", got)
		}
	}
}
