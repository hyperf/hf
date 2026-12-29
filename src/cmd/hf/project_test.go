package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
)

func TestInvalidScaffold(t *testing.T) {
	for _, v := range []string{"latest", "main", "v1", "v2.0.0", "v1.0.0+build", "v1.2.3\nreplace foo => bar"} {
		if err := bundle.CreateVersion(filepath.Join(t.TempDir(), "app"), "example.org/p", v); err == nil {
			t.Fatal(v)
		}
	}
	for _, name := range []string{"", bundle.Framework, "../../x", "bad\nkey", "/x", bundle.Framework + "/src/config"} {
		if err := bundle.Create(filepath.Join(t.TempDir(), "app"), name); err == nil {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"main", "func", "testdata", "../staff", "a-b", "serve", "vendor", "internal"} {
		for _, kind := range []string{"module", "api", "rpc", "job", "consumer", "command"} {
			if err := run([]string{"make", kind, name, t.TempDir()}); err == nil || !strings.Contains(err.Error(), "invalid module name") {
				t.Fatal(kind, name, err)
			}
		}
	}
	for _, name := range []string{"reports:show", "reports ../show", "reports --help", "serve show", "reports  show", "reports show\n"} {
		if err := run([]string{"make", "command", name, t.TempDir()}); err == nil || !strings.Contains(err.Error(), "invalid module name") {
			t.Fatalf("accepted invalid command %q: %v", name, err)
		}
	}
}

func TestProjectWorkflow(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	parent := t.TempDir()
	file := filepath.Join(parent, "go.work")
	work := []byte("go 1.26.0\nuse .\n")
	if err := os.WriteFile(file, work, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", file)
	target := filepath.Join(parent, "sample")
	if err := run([]string{"new", target, "example.org/sample"}); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("GOWORK") != file {
		t.Fatal("environment not restored")
	}
	if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, work) {
		t.Fatal("modified parent workspace")
	}
	t.Setenv("GOWORK", "off")
	if err := run([]string{"new", target}); err == nil {
		t.Fatal("overwrote project")
	}
	failed := filepath.Join(parent, "failed")
	t.Setenv("GOMODCACHE", filepath.Join(parent, "empty"))
	if err := run([]string{"new", "--require", "v0.0.1", failed}); err == nil {
		t.Fatal("offline version accepted")
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatal("left failed project")
	}
	if err := run([]string{"make", "module", "catalog", target}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"make", "module", "catalog", target}); err == nil {
		t.Fatal("overwrote module")
	}
	manifest := filepath.Join(target, "wired", "manifest.json")
	before, err := os.ReadFile(manifest)
	if err != nil || !bytes.Contains(before, []byte("/catalog")) {
		t.Fatal(err)
	}
	if err := run([]string{"make", "module", "notify", target}); err == nil || !strings.Contains(err.Error(), "duplicate command") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "modules", "notify")); !os.IsNotExist(err) {
		t.Fatal("left invalid module")
	}
	if b, err := os.ReadFile(manifest); err != nil || !bytes.Equal(before, b) {
		t.Fatal("modified manifest")
	}
	if err := run([]string{"check", target}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HF_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("HF_HTTP_MAX_JSON_BYTES", "100")
	t.Setenv("HF_SHUTDOWN_GRACE", "3s")
	if err := run([]string{"doctor", target}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HF_HTTP_MAX_JSON_BYTES", "invalid-secret")
	if err := run([]string{"doctor", target}); err == nil || strings.Contains(err.Error(), "invalid-secret") {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(before, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", target}); err == nil {
		t.Fatal("missed stale output")
	}
}
