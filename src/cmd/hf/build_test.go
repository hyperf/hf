package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/internal/compiler"
)

func TestM16BuildProject(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	root := filepath.Join(t.TempDir(), "project with spaces")
	if err := bundle.CreateProject(root, "example.org/deploy", bundle.ProjectOptions{Preset: "minimal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Generate(root, false); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	failClean := func(contains string) {
		t.Helper()
		if err := run([]string{"build", root}); err == nil || !strings.Contains(err.Error(), contains) {
			t.Fatalf("expected %q: %v", contains, err)
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.Name() == "dist" || strings.HasPrefix(entry.Name(), ".hf-build-") {
				t.Fatalf("partial build left %q", entry.Name())
			}
		}
	}

	manifest := "wired/manifest.json"
	original := string(read(manifest))
	write(manifest, original+"\n")
	failClean("stale")
	if string(read(manifest)) != original+"\n" {
		t.Fatal("build rewrote the stale manifest")
	}
	write(manifest, original)
	const sentinel = "m16-build-keep-this-fixture-private"
	write("config/local.json", `{"secret":"`+sentinel+`"}`)
	write(".env", "APP_SECRET="+sentinel)
	for _, dir := range []string{"secrets", "private"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		write(dir+"/redis.password", sentinel)
	}
	t.Setenv("HF_SECRETS_DIR", filepath.Join(root, "private"))
	for _, path := range []string{"config/local.json", ".env", "secrets/redis.password", "private/redis.password"} {
		write("probe.go", "package main\nimport _ \"embed\"\n//go:embed "+path+"\nvar probe string\n")
		failClean("must not be embedded")
	}
	write("probe.go", "package main\nvar probe = missingBuildSymbol\n")
	failClean("missingBuildSymbol")
	if err := os.Remove(filepath.Join(root, "probe.go")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HF_CFG__APP__SECRET", sentinel)
	t.Chdir(root)
	if err := run([]string{"build"}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "dist")
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 2 || entries[0].Name() != "SHA256SUMS" || entries[1].Name() != "app" {
		t.Fatalf("unexpected artifact contents: %v, %v", entries, err)
	}
	binary := read("dist/app")
	if bytes.Contains(binary, []byte(sentinel)) || bytes.Contains(binary, []byte(root)) {
		t.Fatal("binary contains config data or build path")
	}
	want := fmt.Sprintf("%x  app\n", sha256.Sum256(binary))
	if got := string(read("dist/SHA256SUMS")); got != want {
		t.Fatalf("checksum mismatch: %s", got)
	}
	if err := run([]string{"build", root}); err == nil || !strings.Contains(err.Error(), "overwrite") {
		t.Fatalf("expected refusal to overwrite dist: %v", err)
	}
	if got := string(read("dist/SHA256SUMS")); got != want {
		t.Fatal("changed existing artifact")
	}
	// Runtime configuration can change after publication without a rebuild.
	write("config/prod.json", `{"app":{"name":"deployed"}}`)
	cmd := exec.CommandContext(t.Context(), filepath.Join(dest, "app"), "app", "info")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HF_ENV=prod", "HF_CONFIG_DIR=" + filepath.Join(root, "config")}
	if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("name=deployed env=prod")) {
		t.Fatalf("run published app: %v %s", err, out)
	}
	t.Log("verified standalone app and SHA256SUMS with external config")
}

func TestM16BuildDestination(t *testing.T) {
	for _, args := range [][]string{{""}, {"--flag"}, {"a", "b"}} {
		if err := buildProject(args); err == nil || err.Error() != usage {
			t.Fatalf("accepted arguments: %q", args)
		}
	}
	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	if err := os.Symlink("missing", dist); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if err := buildProject([]string{root}); err == nil || !strings.Contains(err.Error(), "overwrite") {
		t.Fatalf("expected refusal to replace symlink: %v", err)
	}
	if target, err := os.Readlink(dist); err != nil || target != "missing" {
		t.Fatal("changed existing symlink")
	}
}
