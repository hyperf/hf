package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hyperf/hf/src/internal/compiler"
)

// Run the real CLI entry point in a separate working directory without
// rebuilding hf for every query or mutating the parent test process's cwd.
func TestDiscoveryCLIHelper(t *testing.T) {
	if os.Getenv("HF_DISCOVERY_HELPER") != "1" {
		return
	}
	i := slices.Index(os.Args, "--")
	if i < 0 {
		t.Fatal("missing CLI arguments")
	}
	os.Args = append([]string{"hf"}, os.Args[i+1:]...)
	main()
	os.Exit(0)
}

func discoveryQuery(t *testing.T, dir string, success bool, args ...string) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, append([]string{"-test.run=^TestDiscoveryCLIHelper$", "--"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "HF_DISCOVERY_HELPER=1", "HF_DISCOVERY_REFERENCE=", "GORACE=atexit_sleep_ms=0",
		"HF_ENV=production", "HF_HTTP_ADDR=invalid", "HF_CONFIG_DIR="+filepath.Join(dir, "missing-config"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if success && err == nil && stderr.Len() == 0 {
		return stdout.String()
	}
	if !success && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 && stdout.Len() == 0 && stderr.Len() > 0 {
		return stderr.String()
	}
	t.Fatalf("%q in %s: %v, stdout %q, stderr %q", args, dir, err, stdout.String(), stderr.String())
	return ""
}

func discoverySnapshot(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	files := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestApplicationDiscovery(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	for _, tc := range []struct {
		name, preset, nested, command, usage string
	}{
		{"orders", "orders", "orders", "order", "order ID"},
		{"minimal", "minimal", "app", "serve", "serve [address]"},
		{"service", "service", "app", "jobs publish", "jobs publish MESSAGE"},
		{"custom", "minimal", "app", "describe routes", "describe routes FORMAT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "project with spaces")
			if err := run([]string{"new", "--preset", tc.preset, root, "example.org/demo"}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GOPROXY", "off")
			if tc.name == "minimal" {
				if err := os.Mkdir(filepath.Join(root, "info"), 0755); err != nil {
					t.Fatal(err)
				}
				if got := discoveryQuery(t, root, true, "help", "--app", "app", "info"); !strings.Contains(got, "Usage: app app info") {
					t.Fatal(got)
				}
			}
			nested := filepath.Join(root, "modules", tc.nested)
			var beforeBuild string
			if tc.name == "custom" {
				addDiscoveryCommands(t, root, nested)
				before := discoverySnapshot(t, root)
				beforeBuild = discoveryQuery(t, filepath.Dir(root), true, "list", "--app", "--json", root)
				if !maps.Equal(before, discoverySnapshot(t, root)) {
					t.Fatal("discovery created files in an unbuilt project")
				}
			}
			if err := run([]string{"build", root}); err != nil {
				t.Fatal(err)
			}
			// Only the reference invocation may run the application's Go init.
			cmd := exec.CommandContext(t.Context(), filepath.Join(root, "dist", "app"), "--help", "--json")
			cmd.Dir = root
			cmd.Env = []string{"HF_DISCOVERY_REFERENCE=1", "HF_HTTP_ADDR=invalid", "HF_ENV=production"}
			reference, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			var inventory struct {
				Commands []struct{ Name, Usage string }
			}
			if err := json.Unmarshal(reference, &inventory); err != nil {
				t.Fatal(err)
			}
			names := map[string]string{}
			for _, command := range inventory.Commands {
				if _, dup := names[command.Name]; dup {
					t.Fatalf("duplicate command %q", command.Name)
				}
				names[command.Name] = command.Usage
			}
			if names["serve"] != "serve [address]" || names[tc.command] != tc.usage ||
				tc.name != "custom" && names["describe routes"] != "describe routes [--method METHOD] [--path PREFIX] [--json]" {
				t.Fatalf("unexpected reference %s", reference)
			}
			// A parent workspace excluding this project must neither override
			// the selected module nor be repaired as a side effect.
			parent := filepath.Dir(root)
			work := filepath.Join(parent, "go.work")
			if err := os.WriteFile(work, []byte("go 1.26.0\nuse ./absent\n"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GOWORK", work)
			before := discoverySnapshot(t, parent)
			var help string
			for _, dir := range []string{root, nested} {
				got := discoveryQuery(t, dir, true, "list", "--app", "--json")
				if got != string(reference) {
					t.Fatalf("list in %s: got %q, want %q", dir, got, reference)
				}
				text := discoveryQuery(t, dir, true, append([]string{"help", "--app"}, strings.Fields(tc.command)...)...)
				if !strings.Contains(text, tc.usage) || help != "" && text != help {
					t.Fatalf("help in %s: %q", dir, text)
				}
				help = text
			}
			if got := discoveryQuery(t, parent, true, "help", "--app", "describe", "routes", "--dir", root); !strings.Contains(got, "describe routes") {
				t.Fatal(got)
			}
			if tc.name == "custom" {
				if beforeBuild != string(reference) {
					t.Fatalf("explicit directory before build: %q", beforeBuild)
				}
				if !strings.Contains(help, "My custom routes.") || !strings.Contains(help, "describe routes compact") {
					t.Fatalf("custom route help: %q", help)
				}
				if got := discoveryQuery(t, parent, true, "help", "--app", "help", root); !strings.Contains(got, "help [ARG...]") {
					t.Fatalf("custom help fallback: %q", got)
				}
				if got := discoveryQuery(t, nested, true, "list", "--app"); !strings.Contains(got, "describe routes") || !strings.Contains(got, "serve") {
					t.Fatalf("app list: %q", got)
				}
				discoveryQuery(t, nested, false, "help", "--app", "missing")
				// A nested module blocks the upward search, but an explicit
				// path to another project takes priority over the current cwd.
				other := filepath.Join(root, "framework")
				discoveryQuery(t, other, false, "list", "--app", "--json")
				if got := discoveryQuery(t, other, true, "list", "--app", "--json", nested); got != string(reference) {
					t.Fatal(got)
				}
				for _, flag := range []string{"-o=unexpected", "-debug-actiongraph=graph.json", "-gcflags=-cpuprofile=compiler.out"} {
					t.Setenv("GOFLAGS", flag)
					if got := discoveryQuery(t, nested, false, "list", "--app"); !strings.Contains(got, "GOFLAGS") {
						t.Fatal(got)
					}
				}
				t.Setenv("GOFLAGS", "-mod=mod")
			}
			if !maps.Equal(before, discoverySnapshot(t, parent)) {
				t.Fatal("command lookup modified the project or deployment")
			}
			if tc.name == "custom" {
				checkStaleDiscovery(t, root, nested)
			}
		})
	}
}

func addDiscoveryCommands(t *testing.T, root, dir string) {
	t.Helper()
	const src = `package app
import ("context"; "os")

func init() {
	if os.Getenv("HF_DISCOVERY_REFERENCE") != "1" {
		_ = os.WriteFile(%q, []byte("init"), 0600)
		panic("unexpected app initialization")
	}
}

//hyperf:config
func DiscoveryConfig() map[string]any { panic("unexpected config provider") }

type Trap struct{}
func NewTrap() *Trap { panic("unexpected constructor") }

//hyperf:command help
func OwnHelp(context.Context, []string, *Trap) (string,error) { panic("unexpected execution") }

//hyperf:command describe routes
//hf:summary My custom routes.
//hf:usage describe routes FORMAT
//hf:example describe routes compact
func OwnRoutes(context.Context, []string) (string,error) { panic("unexpected execution") }
`
	data := fmt.Sprintf(src, filepath.Join(root, "init-ran"))
	if err := os.WriteFile(filepath.Join(dir, "discovery.go"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Generate(root, false); err != nil {
		t.Fatal(err)
	}
}

func checkStaleDiscovery(t *testing.T, root, nested string) {
	t.Helper()
	manifest := filepath.Join(root, "wired", "manifest.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	before := discoverySnapshot(t, root)
	for _, args := range [][]string{{"list", "--app", "--json"}, {"help", "--app", "help"}} {
		if got := discoveryQuery(t, nested, false, args...); !strings.Contains(got, "hf generate") {
			t.Fatalf("missing repair hint for %v: %q", args, got)
		}
		if !maps.Equal(before, discoverySnapshot(t, root)) {
			t.Fatalf("stale lookup modified project or deployment: %v", args)
		}
	}
}
