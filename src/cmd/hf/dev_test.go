package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/internal/compiler"
)

func TestDevRoles(t *testing.T) {
	for _, bad := range [][]string{
		{"worker"}, {"--with"}, {"--with", ""}, {"--with", "worker,"}, {"--with", "worker,worker"},
		{"--with", "jobs run", "--with", "worker"}, {"--with", "schedule, worker"},
		{"--with", "jobs:run"}, {"--with", "jobs work,jobs work"}, {"--with", "jobs", "run"},
		{"--with", "serve"}, {"--with", "migrate"}, {"--with", "jobs replay"},
		{"--with", "jobs run,--confirm"}, {"--with", "worker", "--confirm"}, {"--with", "jobs run --force"},
	} {
		if _, err := parseDevRoles(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	roles, err := parseDevRoles(nil)
	if err != nil || len(roles) != 0 {
		t.Fatalf("default roles: %q %v", roles, err)
	}
	allowed := []string{"jobs run", "jobs work", "schedule", "worker"}
	roles, err = parseDevRoles([]string{"--with", strings.Join(allowed, ",")})
	if err != nil || !slices.Equal(roles, allowed) {
		t.Fatalf("roles %q %v", roles, err)
	}
	var commands []compiler.CommandHelp
	for _, name := range allowed {
		commands = append(commands, compiler.CommandHelp{Name: name})
	}
	if err := checkDevRoles(commands, roles); err != nil {
		t.Fatal(err)
	}
	if err := checkDevRoles(commands[:3], roles); err == nil || !strings.Contains(err.Error(), "worker") {
		t.Fatalf("accepted unregistered worker: %v", err)
	}
}

func TestDevPreflight(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("HF_CONFIG_DIR", "config")
	t.Setenv("HF_ENV", "local")
	root := filepath.Join(t.TempDir(), "test app")
	if err := bundle.CreateProject(root, "example.org/dev", bundle.ProjectOptions{Preset: "minimal"}); err != nil {
		t.Fatal(err)
	}
	const worker = `package app
import "context"
func init() { panic("preflight ran the app") }
//hyperf:command jobs run
func Jobs(context.Context, []string) (string, error) { panic("preflight ran a command") }
`
	if err := os.WriteFile(filepath.Join(root, "modules/app/jobs.go"), []byte(worker), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), appFilename())
	if err := compileDev(root, out, []string{"--with", "jobs run,worker"}); err == nil || !strings.Contains(err.Error(), `"worker" is not registered`) {
		t.Fatalf("missing command: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "config/local.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := compileDev(root, out, nil); err == nil || !strings.Contains(err.Error(), "local.json") {
		t.Fatalf("invalid config: %v", err)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatal("invalid build produced an executable", err)
	}
}

func TestDevInputs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	write := func(name, value string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HF_CONFIG_DIR", "")
	for _, name := range []string{"go.mod", "go.sum", "main.go", "framework/src/kernel/app.go", "modules/svc/service.go", "config/local.json", "config/components/audit.json"} {
		write(name, "a")
	}
	read := func() map[string][32]byte {
		t.Helper()
		files, err := devInputs(root)
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	before := read()
	if len(before) != 7 {
		t.Fatalf("watching %v", before)
	}
	for _, name := range []string{"dist/build.go", "dist/config/local.json", "wired/manifest.json",
		"wired/zz_hyperf.gen.go", "wired/helper.go", "archive/past.go", "modules/svc/zz_hyperf_weave.gen.go",
		".hf-build-tmp/local.go", "tmp/stale.go",
		"config/.pending.json", "config/local.json.tmp", "other.json", "modules/.draft.go"} {
		write(name, "b")
	}
	if !maps.Equal(before, read()) {
		t.Fatal("generated or temporary changes caused a reload")
	}
	write("modules/svc/service.go", "b")
	if maps.Equal(before, read()) {
		t.Fatal("missed same-size source change")
	}
	for _, name := range []string{"modules/archive/report.go", "modules/wired/service.go"} {
		before = read()
		write(name, "a")
		if maps.Equal(before, read()) {
			t.Fatalf("ignored business package %s", name)
		}
	}
	for _, dir := range []string{"../external", filepath.Join(filepath.Dir(root), "external")} {
		t.Setenv("HF_CONFIG_DIR", dir)
		before = read()
		write("config/local.json", dir)
		if !maps.Equal(before, read()) {
			t.Fatal("inactive config directory still watched")
		}
		write("../external/local.json", dir)
		after := read()
		if maps.Equal(before, after) {
			t.Fatal("missed external configuration change")
		}
		if err := os.Remove(filepath.Join(root, "../external/local.json")); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(before, read()) {
			t.Fatal("missed removed profile")
		}
	}
}

func TestDevInputsSrcLayout(t *testing.T) {
	t.Setenv("HF_CONFIG_DIR", "")
	parent := t.TempDir()
	modules := filepath.Join(parent, "src", "modules")
	if err := os.MkdirAll(modules, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(parent, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const module = "module example.org/dev\nrequire github.com/hyperf/hf v0.0.0\n"
	write("go.mod", module)
	root, err := discoveryRoot(modules)
	if err != nil {
		t.Fatal(err)
	}
	read := func() map[string][32]byte {
		t.Helper()
		got, err := devInputs(root)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read()
	write("go.mod", module+"// changed\n")
	after := read()
	if maps.Equal(before, after) {
		t.Fatal("missed parent go.mod change")
	}
	write("go.sum", "checksum")
	if maps.Equal(after, read()) {
		t.Fatal("missed parent go.sum creation")
	}
	if err := os.Remove(filepath.Join(parent, "go.sum")); err != nil {
		t.Fatal(err)
	}
	write("unrelated.go", "package other")
	if !maps.Equal(after, read()) {
		t.Fatal("missed parent go.sum deletion or watched unrelated files")
	}
	write("src/go.mod", module)
	before = read()
	write("go.mod", module)
	write("go.sum", "unrelated")
	if !maps.Equal(before, read()) {
		t.Fatal("watched parent module of standalone app named src")
	}
}

func TestDevStopAndJoin(t *testing.T) {
	var active, building devGroup
	for _, group := range []*devGroup{&active, &building} {
		group.dir = t.TempDir()
		for range 3 {
			group.start("role", func(stop <-chan os.Signal) error {
				if sig := <-stop; sig != syscall.SIGTERM {
					t.Errorf("stop %v", sig)
				}
				return nil
			})
		}
	}
	failure := errors.New("stopped")
	active.start("unexpected", func(<-chan os.Signal) error { return failure })
	select {
	case exit := <-active.done:
		active.pending--
		if !errors.Is(exit.err, failure) {
			t.Fatal(exit)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child exit not reported")
	}
	dirs := []string{active.dir, building.dir}
	if err := stopDevGroups(syscall.SIGTERM, &active, &building); err != nil {
		t.Fatal(err)
	}
	if err := stopDevGroups(os.Interrupt, &active, &building); err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatal("temporary build directory survived", dir)
		}
	}
}
