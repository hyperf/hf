package main

import (
	"bytes"
	"errors"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperf/hf"
)

func TestMakePackageTemplates(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "modules"), 0755); err != nil {
		t.Fatal(err)
	}
	// Check every template without invoking the Go tool once per kind.
	for _, kind := range []string{
		"api", "aspect", "command", "component", "consumer", "job", "listener",
		"middleware", "module", "request", "request --patch", "rpc", "service",
	} {
		t.Run(kind, func(t *testing.T) {
			want := strings.Fields(kind)[0] + "_billing"
			if kind == "api" || kind == "module" {
				want = "billing"
			}
			orig, err := planModule(append(strings.Fields(kind), "billing", root))
			if err != nil || orig.pkg != want {
				t.Fatalf("default package: want %s, got %+v, %v", want, orig, err)
			}
			custom, err := planModule(append(strings.Fields(kind), "--pkg", "invoices", "billing", root))
			if err != nil || custom.pkg != "invoices" {
				t.Fatalf("custom package: %+v, %v", custom, err)
			}
			// Only the package clause and package documentation may differ.
			expected := strings.Replace(orig.source, "package "+want+"\n", "package invoices\n", 1)
			expected = strings.Replace(expected, "// Package "+want+" ", "// Package invoices ", 1)
			if custom.source != expected || !strings.Contains(custom.source, "package invoices\n") || orig.note != custom.note {
				t.Fatalf("package or business name changed unexpectedly: %s", custom.source)
			}
			if _, err := format.Source([]byte(custom.source)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMakePackageConflict(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "modules", "service_billing")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "entry.go")
	const original = "package service_billing\n"
	if err := os.WriteFile(file, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"make", "service", "--pkg", "service_billing", "billing", root},
		{"make", "service", "billing", root},
		{"make", "module", "service_billing", root},
		{"make", "request", "--pkg", "service_billing", "--patch", "edit", root},
		{"make", "request", "--patch", "--pkg", "service_billing", "edit", root},
	} {
		err := run(args)
		if !errors.Is(err, os.ErrExist) || !strings.Contains(err.Error(), "--pkg") || !strings.Contains(err.Error(), dir) {
			t.Errorf("%q: expected conflict with package hint, got %v", args, err)
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != original {
			t.Fatalf("%q: existing module changed: %q, %v", args, data, err)
		}
	}
}

func TestInvalidMakePackage(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "modules"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{
		"", "_", "_hidden", "7days", "a-b", "a/b", "../escape", "a b", "func", "main", "init",
		"vendor", "internal", "testdata", "con", "nul", "com1", strings.Repeat("p", 64),
	} {
		err := run([]string{"make", "module", "--pkg", pkg, "billing", root})
		if err == nil || !strings.Contains(err.Error(), "invalid --pkg") {
			t.Errorf("invalid package %q: %v", pkg, err)
		}
	}
	for _, args := range [][]string{
		{"module", "--pkg"}, {"module", "--pkg", "billing"},
		{"module", "--pkg", "one", "--pkg", "two", "billing", root},
		{"module", "--pkg", "one", "../escape", root},
		{"module", "billing", "--pkg", "one", root},
		{"service", "--pkg", "one", "bad__key", root},
		{"command", "--pkg", "one", "serve show", root},
		{"command", "--patch", "--pkg", "one", "order show", root},
	} {
		if err := run(append([]string{"make"}, args...)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, "modules")); err != nil || len(entries) != 0 {
		t.Fatalf("invalid arguments changed project: %v, %v", entries, err)
	}
}

func TestModuleGenerators(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	root := filepath.Join(t.TempDir(), "demo")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, path))
		must(err)
		return data
	}
	must(hf.CreateProject(root, "example.org/demo", hf.ProjectOptions{Preset: "minimal"}))
	must(run([]string{"generate", root}))

	// A conflict discovered after weaving must remove the wrapper as well as
	// the newly created source, leaving the previous assembly intact.
	const manifest, code = "wired/manifest.json", "wired/zz_hyperf.gen.go"
	before, wired := read(manifest), read(code)
	conflict := filepath.Join(root, "modules", "app", "conflict.go")
	must(os.WriteFile(conflict, []byte(`package app
import "context"
//hyperf:command app info
func Conflict(context.Context, []string) (string, error) { return "", nil }
`), 0600))
	if err := run([]string{"make", "aspect", "--pkg", "decorators", "note", root}); err == nil || !strings.Contains(err.Error(), "duplicate command") {
		t.Fatalf("expected assembly conflict, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "modules", "decorators")); !os.IsNotExist(err) {
		t.Fatalf("left partial aspect: %v", err)
	}
	if !bytes.Equal(before, read(manifest)) || !bytes.Equal(wired, read(code)) {
		t.Fatal("failed generation changed assembly")
	}
	must(os.Remove(conflict))

	must(run([]string{"make", "command", "order show", root}))
	const report = "modules/command_order_show/entry.go"
	src := read(report)
	if !bytes.Contains(src, []byte("//hyperf:command order show\n")) || !bytes.Contains(src, []byte("//hf:usage order show TEXT\n")) {
		t.Fatalf("missing command or usage in %s", src)
	}
	if err := run([]string{"make", "command", "order_show", root}); !errors.Is(err, os.ErrExist) || !bytes.Equal(src, read(report)) {
		t.Fatalf("package collision changed the existing command or returned %v", err)
	}
	must(run([]string{"make", "command", "--pkg", "orders", "order_show", root}))
	if !bytes.HasPrefix(read("modules/orders/entry.go"), []byte("package orders\n")) || !bytes.Equal(src, read(report)) {
		t.Fatal("custom package did not preserve both commands")
	}

	for _, kind := range []string{"middleware", "listener", "request", "aspect"} {
		if err := run([]string{"make", kind, "../invalid", root}); err == nil || !strings.Contains(err.Error(), "invalid module name") {
			t.Fatalf("%s: invalid name: %v", kind, err)
		}
		args := []string{"make", kind, "note", root}
		must(run(args))
		path := "modules/" + kind + "_note/entry.go"
		original := read(path)
		if err := run(args); !errors.Is(err, os.ErrExist) || !bytes.Equal(original, read(path)) {
			t.Fatalf("%s: duplicate generation changed existing module or returned %v", kind, err)
		}
	}
	must(run([]string{"check", root}))
	must(os.WriteFile(filepath.Join(root, "generated_test.go"), []byte(generatedModuleTest), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-mod=readonly", "-count=1", "-run", "^TestGeneratedModules$", ".")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated project: %v\n%s", err, out)
	}
}

const generatedModuleTest = `package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.org/demo/modules/aspect_note"
	"example.org/demo/modules/listener_note"
	"example.org/demo/modules/middleware_note"
	"example.org/demo/modules/request_note"
	"example.org/demo/wired"
	"github.com/hyperf/hf/kernel"
	"github.com/hyperf/hf/validation"
	"github.com/hyperf/hf/web"
)

func TestGeneratedModules(t *testing.T) {
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CONFIG_DIR", "config")
	app, err := wired.Build()
	if err != nil { t.Fatal(err) }
	defer func() { if err := app.Close(); err != nil { t.Error(err) } }()
	for _, name := range []string{"order show", "order_show"} {
		if out, err := app.Call(t.Context(), name, "all"); err != nil || out != name+": all" {
			t.Fatal(name, out, err)
		}
	}
	request := func(text string) *http.Request {
		r := httptest.NewRequest("POST", "/note", strings.NewReader("{\"text\":\""+text+"\"}"))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	if _, err := request_note.Bind(request("valid"), nil); !errors.Is(err, validation.ErrUnauthorized) {
		t.Fatal("missing authorization", err)
	}
	for _, input := range []string{"  ", strings.Repeat("a", 129)} {
		if _, err := request_note.Bind(request(input), validation.Allow); err == nil {
			t.Fatal("accepted invalid text", input)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	service := new(aspect_note.Service)
	if _, err := service.Process(ctx, "value"); !errors.Is(err, context.Canceled) {
		t.Fatal("missing cancellation", err)
	}
	e := &listener_note.Event{Text: "skip"}
	if err := listener_note.Handle(ctx, e); !errors.Is(err, context.Canceled) || e.Characters != 0 {
		t.Fatal("canceled event", err, e)
	}
	headers := make(http.Header)
	calls := 0
	handle := middleware_note.Wrap(func(r *http.Request) (web.Response, error) {
		calls++
		in, err := request_note.Bind(r, validation.Allow)
		if err != nil { return web.Response{}, err }
		text, err := service.Process(r.Context(), in.Text)
		if err != nil { return web.Response{}, err }
		event := &listener_note.Event{Text: text}
		if err := kernel.Publish(r.Context(), app.Bus, event); err != nil { return web.Response{}, err }
		if text != "你好" || event.Characters != 2 { t.Fatal(text, event) }
		return web.Response{Status: 200, Headers: headers}, nil
	})
	out, err := handle(request("  你好  "))
	if err != nil || calls != 1 || len(headers) != 0 || out.Headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(out, calls, headers, err)
	}
}
`
