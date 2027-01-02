package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPCrossBindingCache(t *testing.T) {
	root, hf := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	lib := filepath.Join(dir, "lib")
	for _, path := range []string{lib, filepath.Join(app, "trace")} {
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, lib, "go.mod", "module example.org/lib\ngo 1.26.0\n")
	writeTestFile(t, lib, "lib.go", "package lib\nfunc Value() int { return 0 }\n")
	writeTestFile(t, app, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
require example.org/lib v0.0.0
replace example.org/lib => ../lib
`, filepath.ToSlash(root)))
	writeTestFile(t, filepath.Join(app, "trace"), "trace.go", `package trace
import ("context"; "github.com/hyperf/hf/aop")
func One(_ context.Context, p aop.Point) error { aop.SetValue(p, 1); return nil }
func Two(_ context.Context, p aop.Point) error { aop.SetValue(p, 2); return nil }
`)
	exe := filepath.Join(dir, "app.exe")
	build := func(name string, value int) string {
		t.Helper()
		writeTestFile(t, app, "main.go", fmt.Sprintf(`package main
import ("example.org/app/trace"; "example.org/lib"; "github.com/hyperf/hf/aop")
var _ = aop.Weave(lib.Value, aop.WithAspect(aop.Func(trace.%s)))
func main() { println(lib.Value()) }
`, name))
		log := runCmdStderr(t, app, hf, "go", "build", "-trimpath", "-gcflags=example.org/lib=-N -l", "-x", "-o", exe, ".")
		if got := strings.TrimSpace(runCmd(t, app, exe)); got != fmt.Sprint(value) {
			t.Fatalf("got %q, want %d", got, value)
		}
		return log
	}
	build("One", 1)
	log := build("Two", 2)
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(filepath.ToSlash(app))) {
		t.Error("external binding leaked the app source path under -trimpath")
	}
	for line := range strings.Lines(log) {
		if strings.Contains(line, " aop-tool ") && strings.Contains(line, "compile ") &&
			(strings.Contains(line, " -std ") || strings.Contains(line, " -p example.org/app/trace ")) {
			t.Errorf("binding edit recompiled an unrelated package: %s", line)
			break
		}
	}
}
