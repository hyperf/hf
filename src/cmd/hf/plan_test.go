package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/internal/compiler"
	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
)

func planMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Exercise the executable's real stdout and process exit status. The tests do
// not reuse the implementation's JSON types or file diff.
type observedPlan struct {
	Framework struct {
		Module, Kind, Version string
		Legacy                bool
	}
	Changes []struct{ Kind, Name, Action, Before, After, Via string }
	Notes   []string
}

func planQuery(t *testing.T, root, code string, args ...string) observedPlan {
	t.Helper()
	before := discoverySnapshot(t, root)
	bin, err := os.Executable()
	planMust(t, err)
	cmd := exec.CommandContext(t.Context(), bin, append([]string{"-test.run=^TestDiscoveryCLIHelper$", "--"}, append(args, "--json")...)...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "HF_DISCOVERY_HELPER=1", "GORACE=atexit_sleep_ms=0")
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	err = cmd.Run()
	if !maps.Equal(before, discoverySnapshot(t, root)) {
		t.Fatal("preview changed the application")
	}
	var got struct {
		Command string
		OK      bool
		Data    observedPlan
		Error   struct{ Code, Hint string }
	}
	if json.Unmarshal(out.Bytes(), &got) != nil || got.Command == "" || got.OK != (code == "") || got.OK != (err == nil) || got.Error.Code != code || !got.OK && got.Error.Hint == "" {
		t.Fatalf("%v: %v stdout %q stderr %q", args, err, out.String(), diagnostics.String())
	}
	if strings.Contains(out.String()+diagnostics.String(), "not-for-display") {
		t.Fatal("leaked file contents")
	}
	return got.Data
}

func (p observedPlan) expect(t *testing.T, kind, name, action string) {
	t.Helper()
	for _, c := range p.Changes {
		if c.Kind == kind && c.Name == name && c.Action == action {
			return
		}
	}
	t.Fatalf("missing %s %q %s in %+v", kind, name, action, p.Changes)
}

func TestUpgradePlan(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	root := filepath.Join(t.TempDir(), "demo")
	planMust(t, bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
	file := filepath.Join(root, "framework/src/local.go")
	planMust(t, os.WriteFile(file, []byte("not-for-display"), 0600))
	p := planQuery(t, root, "", "upgrade", "--plan")
	if p.Framework.Kind != "bundled" || len(p.Notes) == 0 {
		t.Fatal(p)
	}
	p.expect(t, "runtime", "framework/src/local.go", "local-only")
	if out := discoveryQuery(t, filepath.Join(root, "modules"), true, "upgrade", "--plan"); !strings.Contains(out, "bundled") || strings.Contains(out, "not-for-display") {
		t.Fatal(out)
	}
	const current = bundle.Framework
	const old = "github.com/hyperf/hyperf-go"
	for _, tc := range []struct{ path, replace, kind string }{
		{current, "", "pinned"}, {old, "", "pinned"},
		{current, " => ../not-for-display", "local-replacement"},
		{current, " v1.2.4 => ../not-for-display", "pinned"},
		{current, " => example.org/mirror v1.3.0", "module-replacement"},
		{old, " => ../not-for-display", "local-replacement"},
	} {
		mod := "module example.org/demo\n\nrequire " + tc.path + " v1.2.3\n"
		if tc.replace != "" {
			mod += "replace " + tc.path + tc.replace + "\n"
		}
		planMust(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0600))
		p = planQuery(t, root, "", "upgrade", "--plan")
		if p.Framework.Kind != tc.kind || p.Framework.Module != tc.path || p.Framework.Version != "v1.2.3" || p.Framework.Legacy != (tc.path == old) || len(p.Notes) == 0 {
			t.Fatalf("%+v: %+v", tc, p)
		}
	}
	planQuery(t, root, "invalid_arguments", "upgrade")
	planQuery(t, root, "invalid_arguments", "upgrade", "--plan", "--plan")
	planQuery(t, root, "invalid_arguments", "component", "remove", "example.org/plugin")
	mod := "module example.org/demo\nrequire " + current + " v0.1.0\nrequire " + old + " v0.1.0\n"
	planMust(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0600))
	planQuery(t, root, "framework_conflict", "upgrade", "--plan")
}

func TestUpgradeRuntimeMissing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "demo")
	planMust(t, bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
	planMust(t, os.Remove(filepath.Join(root, "framework/src/kernel/app.go")))
	planMust(t, os.Remove(filepath.Join(root, "framework/LICENSE.hyperf")))
	p := planQuery(t, root, "", "upgrade", "--plan")
	p.expect(t, "runtime", "framework/src/kernel/app.go", "missing")
	p.expect(t, "runtime", "framework/LICENSE.hyperf", "missing")
	if len(p.Changes) != 2 {
		t.Fatalf("optional packages flagged as missing: %+v", p.Changes)
	}
}

func TestUpgradeReplacementConflict(t *testing.T) {
	root := t.TempDir()
	planMust(t, os.Mkdir(filepath.Join(root, "modules"), 0700))
	mod := `module example.org/app
require github.com/hyperf/hf v1.2.3
replace github.com/hyperf/hf v1.2.3 => example.org/mirror v1.2.4
replace github.com/hyperf/hf => ../old
`
	planMust(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0600))
	if p := planQuery(t, root, "", "upgrade", "--plan"); p.Framework.Kind != "module-replacement" {
		t.Fatal("specific replacement ignored", p)
	}
	mod += "replace github.com/hyperf/hf => ../another\n"
	planMust(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0600))
	planQuery(t, root, "framework_conflict", "upgrade", "--plan")
}

func TestUpgradePlanReplacement(t *testing.T) {
	root := t.TempDir()
	planMust(t, os.Mkdir(filepath.Join(root, "modules"), 0700))
	replace := func(target string) {
		t.Helper()
		const mod = "module example.org/demo\nrequire github.com/hyperf/hf v1.2.3\nreplace github.com/hyperf/hf => "
		planMust(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod+target+"\n"), 0600))
	}
	replace(`"https://not-for-display@example.org/mirror" v1.2.3`)
	if msg := discoveryQuery(t, root, false, "upgrade", "--plan"); strings.Contains(msg, "not-for-display") {
		t.Fatal("exposed a private replacement URL")
	}
	planQuery(t, root, "invalid_project", "upgrade", "--plan")
	checkMigration := func() {
		t.Helper()
		p := planQuery(t, root, "", "upgrade", "--plan")
		notes := strings.Join(p.Notes, " ")
		if !p.Framework.Legacy || !strings.Contains(notes, "hf weave") || !strings.Contains(notes, "go list -m all") || !strings.Contains(notes, "framework/go.mod") {
			t.Fatal(p)
		}
		planQuery(t, root, "legacy_framework", "component", "remove", "--dry-run", "example.org/plugin")
	}
	replace(previousFramework + " v1.2.3")
	checkMigration()
	replace("./framework")
	planMust(t, os.Mkdir(filepath.Join(root, "framework"), 0700))
	planMust(t, os.WriteFile(filepath.Join(root, "framework/go.mod"), []byte("module "+previousFramework+"\n"), 0600))
	checkMigration()
}

func TestPreviewCopy(t *testing.T) {
	// nearestModule supplies a canonical root even when TMPDIR is a symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	dst := filepath.Join(t.TempDir(), "copy")
	t.Setenv("HF_SECRETS_DIR", filepath.Join(root, "mounted"))
	t.Setenv("HF_CONFIG_DIR", "profiles")
	private := []string{".env", "modules/app/.env.local", "config/local.json", "config/components/plugin.json", "secrets/db", "profiles/custom.json", "mounted/password"}
	files := []string{"go.mod", "modules/app/app.go", "modules/app/views/page.html", "modules/app/fixture.json"}
	for _, name := range append(private, files...) {
		path := filepath.Join(root, name)
		planMust(t, os.MkdirAll(filepath.Dir(path), 0700))
		planMust(t, os.WriteFile(path, []byte("fixture"), 0600))
	}
	_, err = projectFiles(root, dst)
	planMust(t, err)
	for _, name := range private {
		if _, err := os.Lstat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatal("copied private data", name)
		}
	}
	for _, name := range files {
		if data, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(data) != "fixture" {
			t.Fatal("missing build input", name)
		}
	}
}

func TestPreviewInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix process signals")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "app")
	planMust(t, bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
	t.Setenv("TMPDIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Interrupt the helper while it waits for the very first Go query.
	const proxy = "#!/bin/sh\nkill -INT \"$PPID\"\nsleep 0.2\nexit 1\n"
	planMust(t, os.WriteFile(filepath.Join(dir, "go"), []byte(proxy), 0700))
	planQuery(t, root, "preview_interrupted", "component", "remove", "--dry-run", "example.org/plugin")
	if files, err := filepath.Glob(filepath.Join(dir, "hf-preview-*")); err != nil || len(files) != 0 {
		t.Fatal("interrupted preview left a copy", files, err)
	}
}

func TestPreviewUnknownVersion(t *testing.T) {
	const id = "example.org/plugin"
	plan := &compiler.Plan{Catalog: map[string]compiler.ComponentInfo{id: {}}}
	if activeComponents(plan)[id] != "unknown" {
		t.Fatal("missing version does not prove a local source")
	}
	const replacement = "example.org/mirror@v1.2.3"
	plan.Catalog[id] = compiler.ComponentInfo{Replacement: replacement}
	if activeComponents(plan)[id] != replacement {
		t.Fatal("lost versioned replacement")
	}
}

func TestPreviewTelemetry(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "demo")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	planMust(t, bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
	planMust(t, run([]string{"generate", root}))
	componentPlanProxy(t, dir)
	for _, tc := range []struct{ key, path string }{{"XDG_CONFIG_HOME", ".config"}, {"TEST_TELEMETRY_DIR", "telemetry"}} {
		t.Run(tc.key, func(t *testing.T) {
			path := filepath.Join(root, tc.path)
			t.Setenv("TEST_TELEMETRY_DIR", "")
			t.Setenv(tc.key, path)
			planQuery(t, root, "", "component", "install", "--dry-run", "example.org/addons/audit@v1.2.3")
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("successful preview created telemetry", err)
			}
			planQuery(t, root, "component_version_conflict", "component", "install", "--dry-run", "example.org/addons/future@v1.2.3")
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("failed preview created telemetry", err)
			}
		})
	}
}

func TestPreviewIsolation(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	planMust(t, bundle.Create(root, "example.org/demo"))
	query := func(t *testing.T, code string) {
		t.Helper()
		planQuery(t, root, code, "component", "remove", "--dry-run", "example.org/plugin")
	}
	t.Run("temp", func(t *testing.T) {
		t.Setenv("TMPDIR", root)
		t.Setenv("TMP", root)
		t.Setenv("TEMP", root)
		query(t, "unsafe_temp")
	})
	t.Run("redirect", func(t *testing.T) {
		t.Setenv("GOFLAGS", "-debug-actiongraph="+filepath.Join(root, "graph.json"))
		query(t, "preview_failed")
	})
	t.Run("cache", func(t *testing.T) {
		t.Setenv("GOCACHE", filepath.Join(root, "cache"))
		query(t, "unsafe_cache")
	})
	t.Run("symlink", func(t *testing.T) {
		planMust(t, os.Symlink(filepath.Join(root, "go.mod"), filepath.Join(root, "link")))
		query(t, "unsupported_file")
	})
}

func TestComponentDryRun(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "demo")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	planMust(t, bundle.CreateProject(root, "example.org/demo", bundle.ProjectOptions{Preset: "minimal"}))
	planMust(t, run([]string{"generate", root}))
	planMust(t, os.Mkdir(filepath.Join(root, "dist"), 0700))
	planMust(t, os.WriteFile(filepath.Join(root, "dist/app"), []byte("not-for-display"), 0600))
	componentPlanProxy(t, dir)
	work := filepath.Join(dir, "tmp")
	planMust(t, os.Mkdir(work, 0700))
	t.Setenv("TMPDIR", work)
	const name = "example.org/addons/audit"
	const target = name + "@v1.2.3"
	const dep = "example.org/addons/shared"
	planQuery(t, root, "component_version_conflict", "component", "install", "--dry-run", "example.org/addons/future@v1.2.3")
	planQuery(t, root, "invalid_arguments", "component", "install", "--dry-run", "--dry-run", target)
	planQuery(t, root, "invalid_arguments", "component", "install", "--dry-run", name+"@latest")
	p := planQuery(t, root, "", "component", "install", "--dry-run", target)
	p.expect(t, "component", name, "added")
	p.expect(t, "component", dep, "added")
	for _, c := range p.Changes {
		if c.Kind == "component" && c.Name == dep && (c.Via != name || c.After != "v1.2.3") {
			t.Fatalf("missing transitive origin/version: %+v", c)
		}
	}
	p.expect(t, "command", "audit show", "added")
	p.expect(t, "module", "example.org/addons", "added")
	applyAndCompare(t, root, p, "install", target)
	planMust(t, run([]string{"component", "publish", name, root}))
	config := "config/components/components.audit.json"
	planMust(t, os.WriteFile(filepath.Join(root, config), []byte(`{"secret":"not-for-display"}`), 0600))
	planMust(t, run([]string{"component", "add", dep, root}))
	p = planQuery(t, root, "", "component", "remove", name, "--dry-run")
	p.expect(t, "component", name, "removed")
	p.expect(t, "component", dep, "retained")
	p.expect(t, "command", "audit show", "removed")
	p.expect(t, "config", config, "retained")
	if !strings.Contains(strings.Join(p.Notes, " "), "differs") {
		t.Fatal(p.Notes)
	}
	applyAndCompare(t, root, p, "remove", name)
	dirs, err := filepath.Glob(filepath.Join(root, "modules/hfcomponent_*/entry.go"))
	planMust(t, err)
	if len(dirs) != 1 {
		t.Fatal(dirs)
	}
	file, err := os.OpenFile(dirs[0], os.O_APPEND|os.O_WRONLY, 0600)
	planMust(t, err)
	_, err = file.WriteString("// not-for-display\n")
	planMust(t, err)
	planMust(t, file.Close())
	planQuery(t, root, "modified_registration", "component", "remove", "--dry-run", dep)
	if files, err := filepath.Glob(filepath.Join(work, "hf-preview-*")); err != nil || len(files) != 0 {
		t.Fatal("leaked preview directory", files, err)
	}
}

func TestPinnedPreview(t *testing.T) {
	dir := t.TempDir()
	componentPlanProxy(t, dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GONOSUMDB", "example.org,"+bundle.Framework)
	const pin = "v0.1.0-beta.1"
	// Package just the embedded runtime as a local pinned dependency.
	offline := filepath.Join(dir, "source")
	planMust(t, bundle.CreateProject(offline, "example.org/source", bundle.ProjectOptions{Preset: "minimal"}))
	runtime := filepath.Join(offline, "framework")
	prefix := filepath.Join(dir, "proxy", bundle.Framework, "@v", pin)
	planMust(t, os.MkdirAll(filepath.Dir(prefix), 0700))
	data, err := os.ReadFile(filepath.Join(runtime, "go.mod"))
	planMust(t, err)
	planMust(t, os.WriteFile(prefix+".mod", data, 0600))
	planMust(t, os.WriteFile(prefix+".info", []byte(`{"Version":"v0.1.0-beta.1","Time":"2026-01-01T00:00:00Z"}`), 0600))
	planMust(t, os.WriteFile(filepath.Join(filepath.Dir(prefix), "list"), []byte(pin+"\n"), 0600))
	f, err := os.Create(prefix + ".zip")
	planMust(t, err)
	planMust(t, modzip.CreateFromDir(f, module.Version{Path: bundle.Framework, Version: pin}, runtime))
	planMust(t, f.Close())
	root := filepath.Join(dir, "pinned")
	planMust(t, run([]string{"new", "--preset", "minimal", "--require", pin, root, "example.org/pinned"}))
	planQuery(t, root, "component_version_conflict", "component", "install", "--dry-run", "example.org/addons/future@v1.2.3")
	const target = "example.org/addons/audit@v1.2.3"
	p := planQuery(t, root, "", "component", "install", "--dry-run", target)
	if p.Framework.Kind != "pinned" || p.Framework.Version != pin {
		t.Fatal(p.Framework)
	}
	applyAndCompare(t, root, p, "install", target)
	// A conflict in an existing registration must keep its version diagnostic,
	// even when it occurs during the initial assembly check.
	const source = "package app\n//hyperf:component\nimport _ \"example.org/addons/future\"\n"
	planMust(t, os.WriteFile(filepath.Join(root, "modules/app/future.go"), []byte(source), 0600))
	planQuery(t, root, "component_version_conflict", "component", "remove", "--dry-run", "example.org/addons/audit")
}

func applyAndCompare(t *testing.T, root string, p observedPlan, verb, target string) {
	t.Helper()
	before := discoverySnapshot(t, root)
	planMust(t, run([]string{"component", verb, target, root}))
	after := discoverySnapshot(t, root)
	changes := map[string]string{}
	for _, change := range p.Changes {
		if change.Kind == "file" {
			changes[change.Name] = change.Action
		}
	}
	actual := map[string]string{}
	for path := range before {
		if after[path] == before[path] {
			continue
		}
		rel, err := filepath.Rel(root, path)
		planMust(t, err)
		action := "modified"
		if _, ok := after[path]; !ok {
			action = "removed"
		}
		actual[filepath.ToSlash(rel)] = action
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			rel, err := filepath.Rel(root, path)
			planMust(t, err)
			actual[filepath.ToSlash(rel)] = "added"
		}
	}
	if len(actual) == 0 || !maps.Equal(actual, changes) {
		t.Fatalf("actual %v, preview %v", actual, changes)
	}
}

func componentPlanProxy(t *testing.T, dir string) {
	t.Helper()
	cache, proxy := filepath.Join(dir, "cache"), filepath.Join(dir, "proxy")
	t.Setenv("GOMODCACHE", cache)
	t.Setenv("GOPROXY", (&url.URL{Scheme: "file", Path: proxy}).String())
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GONOSUMDB", "example.org")
	t.Cleanup(func() {
		_ = filepath.WalkDir(cache, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				return os.Chmod(path, 0700)
			}
			return err
		})
	})
	prefix := filepath.Join(proxy, "example.org/addons/@v/v1.2.3")
	planMust(t, os.MkdirAll(filepath.Dir(prefix), 0700))
	const mod = "module example.org/addons\n\ngo 1.26.0\n"
	planMust(t, os.WriteFile(prefix+".mod", []byte(mod), 0600))
	planMust(t, os.WriteFile(prefix+".info", []byte(`{"Version":"v1.2.3","Time":"2026-01-01T00:00:00Z"}`), 0600))
	planMust(t, os.WriteFile(filepath.Join(filepath.Dir(prefix), "list"), []byte("v1.2.3\n"), 0600))
	f, err := os.Create(prefix + ".zip")
	planMust(t, err)
	z := zip.NewWriter(f)
	for path, data := range map[string]string{
		"go.mod": mod,
		"shared/shared.go": `package shared
func ConfigProvider()map[string]any{return nil}
`,
		"future/future.go": `package future
const HFMinVersion = "v1.2.3"
func ConfigProvider()map[string]any{return nil}
`,
		"audit/audit.go": `package audit
import "context"
//hyperf:component
import _ "example.org/addons/shared"
func init(){panic("not-for-display")}
const HFConfigTemplate = "{\"limit\":10}"
//hyperf:config path=components.audit
func ConfigProvider()map[string]any{panic("not-for-display")}
//hyperf:command audit show
func Show(context.Context, []string)(string,error){panic("not-for-display")}
`,
	} {
		w, err := z.Create("example.org/addons@v1.2.3/" + path)
		planMust(t, err)
		_, err = w.Write([]byte(data))
		planMust(t, err)
	}
	planMust(t, z.Close())
	planMust(t, f.Close())
}
