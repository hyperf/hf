package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
)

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
	must(bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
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
	if err := run([]string{"make", "aspect", "note", root}); err == nil || !strings.Contains(err.Error(), "duplicate command") {
		t.Fatalf("expected assembly conflict, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "modules", "aspect_note")); !os.IsNotExist(err) {
		t.Fatalf("left partial aspect: %v", err)
	}
	if !bytes.Equal(before, read(manifest)) || !bytes.Equal(wired, read(code)) {
		t.Fatal("failed generation changed assembly")
	}
	must(os.Remove(conflict))

	must(run([]string{"make", "command", "reports show", root}))
	const report = "modules/command_reports_show/entry.go"
	src := read(report)
	if !bytes.Contains(src, []byte("//hyperf:command reports show\n")) || !bytes.Contains(src, []byte("//hf:usage reports show TEXT\n")) {
		t.Fatalf("missing command or usage in %s", src)
	}
	if err := run([]string{"make", "command", "reports_show", root}); !errors.Is(err, os.ErrExist) || !bytes.Equal(src, read(report)) {
		t.Fatalf("package collision changed the existing command or returned %v", err)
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
	"github.com/hyperf/hf/src/kernel"
	"github.com/hyperf/hf/src/validation"
	"github.com/hyperf/hf/src/web"
)

func TestGeneratedModules(t *testing.T) {
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CONFIG_DIR", "config")
	app, err := wired.Build()
	if err != nil { t.Fatal(err) }
	defer func() { if err := app.Close(); err != nil { t.Error(err) } }()
	if out, err := app.Call(t.Context(), "reports show", "all"); err != nil || out != "reports show: all" {
		t.Fatal(out, err)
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
