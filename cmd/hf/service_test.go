package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperf/hf"
	"github.com/hyperf/hf/internal/compiler"
)

func TestM17ServiceRollback(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GOTOOLCHAIN", "local")
	root := filepath.Join(t.TempDir(), "tiny")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, path))
		must(err)
		return b
	}
	snapshot := func() func() {
		t.Helper()
		const manifest, code = "wired/manifest.json", "wired/zz_hyperf.gen.go"
		before, source := read(manifest), read(code)
		return func() {
			t.Helper()
			if !bytes.Equal(before, read(manifest)) || !bytes.Equal(source, read(code)) {
				t.Fatal("failed generation changed the previous assembly")
			}
		}
	}
	must(run([]string{"new", "--preset", "minimal", root, "example.org/tiny"}))
	unchanged := snapshot()
	modules := filepath.Join(root, "modules")
	checkRemoved := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(modules, name)); !os.IsNotExist(err) {
				t.Fatalf("partial module %s, stat error %v", name, err)
			}
		}
	}
	// The service itself can occupy the directory needed by the second
	// transport. Give the caller an actionable hint and undo both writes.
	err := run([]string{"make", "service", "--pkg", "hfjobs", "greeting", root})
	if !errors.Is(err, os.ErrExist) || !strings.Contains(err.Error(), "--pkg") {
		t.Fatalf("missing package conflict hint: %v", err)
	}
	checkRemoved("hfjobs", "hfrpc")
	unchanged()

	occupied := filepath.Join(modules, "hfjobs")
	must(os.Mkdir(occupied, 0755))
	const user = "package hfjobs\nconst Keep = true\n"
	must(os.WriteFile(filepath.Join(occupied, "entry.go"), []byte(user), 0644))

	// The RPC binding has to succeed before resolution can reach the job.
	create := []string{"make", "service", "greeting", root}
	err = run(create)
	var missing *compiler.MissingBindingError
	if !errors.As(err, &missing) || missing.Type != "*"+hf.Framework+"/queue.Registry" || !errors.Is(err, os.ErrExist) {
		t.Fatalf("wanted conflict while installing the second transport, got %v", err)
	}
	checkRemoved("hfrpc", "service_greeting")
	if string(read("modules/hfjobs/entry.go")) != user {
		t.Fatal("user module was overwritten")
	}
	unchanged()
	t.Log("occupied hfjobs preserved, service and RPC provider rolled back, assembly unchanged")

	must(os.Rename(occupied, filepath.Join(root, "user-jobs")))
	must(run(create))
	plan, err := compiler.Generate(root, true)
	must(err)
	unchanged = snapshot()
	for query, want := range map[string][]string{
		"rpc /greeting/run":         {"RPC [/greeting/run]", "/hfrpc.Server", "scoped example.org/tiny/modules/service_greeting.NewCall"},
		"job greeting":              {"Job [greeting]", "/hfjobs.Registry", "scoped example.org/tiny/modules/service_greeting.NewCall"},
		"command job greeting":      {"command example.org/tiny/modules/service_greeting.Encode"},
		"options services.greeting": {"Options [services.greeting]", "builtin config.Repository"},
	} {
		report, err := plan.Explain(query)
		must(err)
		for _, line := range want {
			if !strings.Contains(report, line) {
				t.Fatalf("explain %q missing %q in %s", query, line, report)
			}
		}
	}
	t.Log("service regenerated, RPC, job and options dependencies explained")

	bad := filepath.Join(modules, "service_greeting", "bad.go")
	for _, tc := range []struct{ source, reason string }{
		{`import "context"
//hyperf:rpc /greeting/run
func Duplicate(context.Context, Input) (Output, error) { return Output{}, nil }`, "duplicate rpc /greeting/run"},
		{`import "context"
//hyperf:job greeting
func Duplicate(context.Context, string, Input) error { return nil }`, "duplicate job greeting"},
		{`import "context"
//hyperf:rpc /other/run
func Bad(context.Context, string) (Output, error) { return Output{}, nil }`, "rpc needs"},
		{`import "context"
//hyperf:job other
func Bad(context.Context, string, []byte) error { return nil }`, "job needs"},
		{`//hyperf:options services.bad__key
type BadOptions struct{}`, "options requires one dotted snake_case"},
	} {
		must(os.WriteFile(bad, []byte("package service_greeting\n"+tc.source+"\n"), 0644))
		if _, err := compiler.Generate(root, false); err == nil || !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), "bad.go:") {
			t.Fatalf("wanted %q and source location, got %v", tc.reason, err)
		}
		unchanged()
	}
	must(os.Remove(bad))
	must(run([]string{"check", root}))
	t.Log("duplicate RPC and job, invalid signatures and options path rejected without rewiring")
}
