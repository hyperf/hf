package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPCrossPackageBindings(t *testing.T) {
	if testing.Short() {
		t.Skip("requires child Go builds")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	bin, app := filepath.Join(dir, "hf.exe"), filepath.Join(dir, "my app")
	runCmd(t, "../..", "go", "build", "-o", bin, "./cmd/hf")
	runCmd(t, dir, bin, "new", "--preset", "minimal", app, "example.org/app")
	mkdir := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Legacy .hf/aop bindings fail fast with a clear migration error across commands.
	t.Run("legacy .hf/aop rejected", func(t *testing.T) {
		legacy := mkdir(filepath.Join(app, ".hf/aop/example.org/app"))
		writeTestFile(t, legacy, "bind.go", "package main\n")
		defer os.RemoveAll(filepath.Join(app, ".hf"))
		for _, args := range [][]string{
			{"check"}, {"go", "build", "."}, {"test", "."}, {"build"},
			{"aop", "explain", ".", "main"}, {"aop", "sync", "--check"}, {"aop", "gen", "--dry-run", "main"},
		} {
			runCmdFail(t, app, bin, ".hf/aop bindings are no longer supported", args...)
		}
	})

	componentPlanProxy(t, dir)
	lib := mkdir(filepath.Join(dir, "lib"))
	writeTestFile(t, lib, "go.mod", "module example.org/lib\n\ngo 1.16\n")
	writeTestFile(t, lib, "lib.go", `package lib
func Run(n int) int { return hidden(n) }
func hidden(n int) int { return n }
`)
	runCmd(t, app, "go", "mod", "edit", "-require=example.org/lib@v0.0.0", "-replace=example.org/lib=../lib", "-require=example.org/addons@v1.2.3")
	runCmd(t, app, "go", "mod", "download", "example.org/addons")

	// Independent aspects package (no dependency on lib or addons).
	writeTestFile(t, mkdir(filepath.Join(app, "aspects")), "aspects.go", `package aspects
import ("context"; "github.com/hyperf/hf/aop")
func Double(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", 2*aop.Arg[int](p, "n"))
	return p.Proceed()
}
func WrapConfig(_ context.Context, p aop.Point) error {
	aop.SetValue(p, map[string]any{"ok": true})
	return nil
}
`)
	writeTestFile(t, app, "main.go", `package main
import ("example.org/addons/shared"; "example.org/lib")
func main() { println(len(shared.ConfigProvider()), lib.Run(2)) }
`)
	const libRule = `package main
import ("example.org/app/aspects"; "github.com/hyperf/hf/aop")
const libTarget = "example.org/lib"
var _ = aop.Require(aop.Weave(aop.Match("hidden").In(libTarget), aop.WithAspect(aop.Func(aspects.Double))))
`
	const sharedRule = `package main
import ("example.org/addons/shared"; "example.org/app/aspects"; "github.com/hyperf/hf/aop")
var _ = aop.Require(aop.Weave(shared.ConfigProvider, aop.WithAspect(aop.Func(aspects.WrapConfig))))
`
	writeTestFile(t, app, "bind_lib.go", libRule)
	writeTestFile(t, app, "bind_shared.go", sharedRule)

	want := func(expected, program string, args ...string) {
		t.Helper()
		if got := strings.TrimSpace(runCmd(t, app, program, args...)); got != expected {
			t.Fatalf("%s %v: got %q, want %q", program, args, got, expected)
		}
	}

	// Native go build now panics at startup because aop.Require lives in ordinary Go source!
	native := filepath.Join(dir, "native.exe")
	runCmd(t, app, "go", "build", "-o", native, ".")
	runCmdFail(t, app, native, "required weaving was not applied")

	runCmd(t, app, bin, "generate", ".")
	if out := runCmd(t, app, bin, "doctor", "."); !strings.Contains(out, "aop OK") {
		t.Fatal(out)
	}
	if out := runCmd(t, app, bin, "aop", "check", "--strict", "--json"); !strings.Contains(out, `"required":true`) || !strings.Contains(out, "bind_shared.go") || !strings.Contains(out, "bind_lib.go") {
		t.Fatalf("unexpected aop check output: %s", out)
	}

	want("1 4", bin, "go", "run", ".")
	want("1 4", bin, "run", "probe")
	runCmd(t, app, bin, "build", ".")
	executable := filepath.Join(app, "dist", "app")
	want("1 4", executable)
	if out := runCmd(t, app, executable, "--help"); !strings.Contains(out, "Commands:") {
		t.Fatalf("missing application help after weaving: %s", out)
	}
	writeTestFile(t, app, "main_test.go", `package main
import ("testing"; "example.org/addons/shared"; "example.org/lib")
func TestWoven(t *testing.T) {
	if len(shared.ConfigProvider()) != 1 || lib.Run(2) != 4 { t.Fatal("missing advice") }
}
`)
	runCmd(t, app, bin, "test", "-coverpkg=example.org/lib,example.org/addons/shared", "-count=1", ".")

	t.Run("explain and usages report original source location", func(t *testing.T) {
		out := runCmd(t, app, bin, "aop", "explain", "example.org/addons/shared", "ConfigProvider")
		if !strings.Contains(out, "aspects.WrapConfig") || !strings.Contains(filepath.ToSlash(out), "bind_shared.go:3") {
			t.Fatal(out)
		}
		usageOut := runCmd(t, app, bin, "aop", "usages", "aspects.WrapConfig")
		if !strings.Contains(usageOut, "example.org/addons/shared.ConfigProvider") || !strings.Contains(filepath.ToSlash(usageOut), "bind_shared.go:3") {
			t.Fatal(usageOut)
		}
	})

	// Build tag toggles activate/deactivate cross-package bindings cleanly.
	writeTestFile(t, app, "bind_shared.go", "//go:build enabled\n\n"+sharedRule)
	want("0 4", bin, "go", "run", ".")
	want("1 4", bin, "go", "run", "-tags=enabled", ".")
	// Unknown target symbol in cross-package Match fails check.
	missing := strings.Replace(sharedRule, `"example.org/addons/shared"; `, "", 1)
	writeTestFile(t, app, "bind_shared.go", strings.Replace(missing, "shared.ConfigProvider", `aop.Match("Missing").In("example.org/addons/shared")`, 1))
	runCmdFail(t, app, bin, "Missing", "check", ".")
	if err := os.Remove(filepath.Join(app, "bind_shared.go")); err != nil {
		t.Fatal(err)
	}
	want("0 4", bin, "go", "run", ".")
	writeTestFile(t, app, "bind_shared.go", sharedRule)
	want("1 4", bin, "go", "run", ".")
	runCmd(t, app, "go", "mod", "verify")

	// Switch lib from local replace to a workspace sibling.
	runCmd(t, app, "go", "mod", "edit", "-dropreplace=example.org/lib", "-droprequire=example.org/lib")
	runCmd(t, dir, "go", "work", "init", "./my app", "./lib")
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	want("1 4", bin, "go", "run", ".")

	t.Run("inactive binding keeps warm cache", func(t *testing.T) {
		t.Setenv("GOWORK", "off")
		t.Setenv("GOCACHE", t.TempDir())
		root, err := filepath.Abs("../..")
		if err != nil {
			t.Fatal(err)
		}
		cacheApp := mkdir(filepath.Join(dir, "cache-app"))
		writeTestFile(t, cacheApp, "go.mod", "module example.org/cacheapp\n\ngo 1.26.0\n\nrequire github.com/hyperf/hf v0.0.0\n\nreplace github.com/hyperf/hf => "+filepath.ToSlash(root)+"\n")
		writeTestFile(t, mkdir(filepath.Join(cacheApp, "asp")), "asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", aop.Arg[int](p, "n")+10)
	return p.Proceed()
}
func Bump(_ context.Context, p aop.Point) error {
	aop.SetValue(p, 99)
	return nil
}
`)
		writeTestFile(t, mkdir(filepath.Join(cacheApp, "sub")), "sub.go", "package sub\nfunc Val() int { return 1 }\n")
		writeTestFile(t, cacheApp, "main.go", `package main
import ("fmt"; "example.org/cacheapp/asp"; "example.org/cacheapp/sub"; "github.com/hyperf/hf/aop")
func Add(n int) int { return n + 1 }
var _ = aop.Require(aop.Weave(Add, aop.WithAspect(aop.Func(asp.Trace))))
func main() { fmt.Println(Add(1), sub.Val()) }
`)
		const inactiveBind = `//go:build inactive

package main
import ("example.org/cacheapp/asp"; "example.org/cacheapp/sub"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(sub.Val, aop.WithAspect(aop.Func(asp.Bump)))
`
		writeTestFile(t, cacheApp, "bind_sub.go", inactiveBind)

		outBin := filepath.Join(dir, "cacheapp.exe")
		countCompiles := func(args ...string) int {
			t.Helper()
			out := runCmd(t, cacheApp, bin, args...)
			count := 0
			for line := range strings.Lines(out) {
				if strings.Contains(line, " aop-tool ") && strings.Contains(line, "compile ") {
					count++
				}
			}
			return count
		}
		runCmd(t, cacheApp, bin, "go", "build", "-o", outBin, ".")
		if got := strings.TrimSpace(runCmd(t, cacheApp, outBin)); got != "12 1" {
			t.Fatalf("warm build: got %q, want 12 1", got)
		}
		if n := countCompiles("go", "build", "-x", "-o", outBin, "."); n != 0 {
			t.Fatalf("warm rebuild compiled %d packages, want 0", n)
		}
		// Editing a comment in an inactive build-tagged cross-package rule keeps cache warm.
		writeTestFile(t, cacheApp, "bind_sub.go", inactiveBind+"// comment change\n")
		if n := countCompiles("go", "build", "-x", "-o", outBin, "."); n != 0 {
			t.Fatalf("inactive binding edit triggered %d compiles, want 0", n)
		}
		// Enabling the build tag weaves sub.Val; disabling reverts.
		runCmd(t, cacheApp, bin, "go", "build", "-tags=inactive", "-o", outBin, ".")
		if got := strings.TrimSpace(runCmd(t, cacheApp, outBin)); got != "12 99" {
			t.Fatalf("enabled inactive tag: got %q, want 12 99", got)
		}
		runCmd(t, cacheApp, bin, "go", "build", "-o", outBin, ".")
		if got := strings.TrimSpace(runCmd(t, cacheApp, outBin)); got != "12 1" {
			t.Fatalf("disabled inactive tag: got %q, want 12 1", got)
		}
		// Updating the cross-package rule body invalidates the cache accurately.
		writeTestFile(t, cacheApp, "bind_sub.go", strings.Replace(inactiveBind, "//go:build inactive\n\n", "", 1))
		runCmd(t, cacheApp, bin, "go", "build", "-o", outBin, ".")
		if got := strings.TrimSpace(runCmd(t, cacheApp, outBin)); got != "12 99" {
			t.Fatalf("activated cross binding: got %q, want 12 99", got)
		}
		if err := os.Remove(filepath.Join(cacheApp, "bind_sub.go")); err != nil {
			t.Fatal(err)
		}
		runCmd(t, cacheApp, bin, "go", "build", "-o", outBin, ".")
		if got := strings.TrimSpace(runCmd(t, cacheApp, outBin)); got != "12 1" {
			t.Fatalf("after removing cross binding: got %q, want 12 1", got)
		}
	})
}

func TestAOPVersionedReproducibleBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("requires child Go builds")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	bin := filepath.Join(dir, "hf.exe")
	runCmd(t, "../..", "go", "build", "-o", bin, "./cmd/hf")
	componentPlanProxy(t, dir)

	app := filepath.Join(dir, "app")
	if err := os.MkdirAll(filepath.Join(app, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, app, "go.mod", "module example.org/repro\n\ngo 1.26.0\n\nrequire (\n\texample.org/addons v1.2.3\n\tgithub.com/hyperf/hf v0.0.0\n)\n\nreplace github.com/hyperf/hf => "+filepath.ToSlash(root)+"\n")
	runCmd(t, app, "go", "mod", "download", "example.org/addons")
	writeTestFile(t, filepath.Join(app, "asp"), "asp.go", `package asp
import ("context"; "github.com/hyperf/hf/aop")
func Wrap(_ context.Context, p aop.Point) error {
	aop.SetValue(p, map[string]any{"ok": true})
	return nil
}
`)
	writeTestFile(t, app, "main.go", `package main
import ("fmt"; "example.org/addons/shared"; "example.org/repro/asp"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(shared.ConfigProvider, aop.WithAspect(aop.Func(asp.Wrap)))
func main() { fmt.Println(len(shared.ConfigProvider())) }
`)

	sharedCache := filepath.Join(dir, "gocache")
	homeA, homeB := filepath.Join(dir, "homeA"), filepath.Join(dir, "homeB")
	build := func(tool, home, out string, args ...string) ([]byte, string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = app
		cmd.Env = append(os.Environ(),
			"GOCACHE="+sharedCache,
			"HOME="+home,
			"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
			"LocalAppData="+filepath.Join(home, "AppData"),
		)
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", tool, args, err, raw)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(runCmd(t, app, out))
		return data, got
	}

	nativeAPath, nativeBPath := filepath.Join(dir, "nativeA.exe"), filepath.Join(dir, "nativeB.exe")
	nativeA, nativeOutA := build("go", homeA, nativeAPath, "build", "-trimpath", "-buildvcs=false", "-o", nativeAPath, ".")
	nativeB, nativeOutB := build("go", homeB, nativeBPath, "build", "-trimpath", "-buildvcs=false", "-o", nativeBPath, ".")
	if nativeOutA != "0" || nativeOutB != "0" || !bytes.Equal(nativeA, nativeB) {
		t.Fatalf("native builds differed across HOME: out=%q/%q equal=%t", nativeOutA, nativeOutB, bytes.Equal(nativeA, nativeB))
	}

	hfA1Path, hfA2Path, hfBPath := filepath.Join(dir, "hfA1.exe"), filepath.Join(dir, "hfA2.exe"), filepath.Join(dir, "hfB.exe")
	hfA1, outA1 := build(bin, homeA, hfA1Path, "go", "build", "-trimpath", "-buildvcs=false", "-o", hfA1Path, ".")
	hfA2, outA2 := build(bin, homeA, hfA2Path, "go", "build", "-trimpath", "-buildvcs=false", "-o", hfA2Path, ".")
	hfB, outB := build(bin, homeB, hfBPath, "go", "build", "-trimpath", "-buildvcs=false", "-o", hfBPath, ".")
	if outA1 != "1" || outA2 != "1" || outB != "1" {
		t.Fatalf("woven outputs: %q %q %q, want 1", outA1, outA2, outB)
	}
	if !bytes.Equal(hfA1, hfA2) {
		t.Fatal("same-HOME HF rebuild produced different bytes")
	}
	metaA := runCmd(t, app, "go", "version", "-m", hfA1Path)
	metaB := runCmd(t, app, "go", "version", "-m", hfBPath)
	replaceA := buildInfoReplace(t, metaA, "example.org/addons")
	replaceB := buildInfoReplace(t, metaB, "example.org/addons")
	cacheSub := filepath.Join("hf", "aop", "v1")
	if !isPathUnder(replaceA, homeA) || !strings.Contains(filepath.Clean(replaceA), cacheSub) {
		t.Fatalf("expected example.org/addons replace under %s (%s), got %q\n%s", homeA, cacheSub, replaceA, metaA)
	}
	if !isPathUnder(replaceB, homeB) || !strings.Contains(filepath.Clean(replaceB), cacheSub) {
		t.Fatalf("expected example.org/addons replace under %s (%s), got %q\n%s", homeB, cacheSub, replaceB, metaB)
	}
	if replaceA == replaceB {
		t.Fatalf("expected distinct replace cache paths across HOME, both were %q", replaceA)
	}
	if bytes.Equal(hfA1, hfB) {
		t.Fatal("unexpected byte-identical binary across different replace cache roots")
	}
	runCmd(t, app, "go", "mod", "verify")
}

func buildInfoReplace(t *testing.T, meta, modPath string) string {
	t.Helper()
	lines := strings.Split(meta, "\n")
	for i, line := range lines {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(fields) >= 3 && fields[1] == "dep" && fields[2] == modPath && i+1 < len(lines) {
			next := strings.Split(strings.TrimRight(lines[i+1], "\r"), "\t")
			if len(next) >= 3 && next[1] == "=>" {
				return next[2]
			}
		}
	}
	t.Fatalf("missing replace entry for %s in go version -m output:\n%s", modPath, meta)
	return ""
}

func isPathUnder(target, root string) bool {
	if r, err := filepath.EvalSymlinks(target); err == nil {
		target = r
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
