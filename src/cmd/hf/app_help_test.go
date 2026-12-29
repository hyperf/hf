package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/internal/compiler"
)

func TestBuiltAppHelp(t *testing.T) {
	t.Setenv("HF_APP_VERSION", "1.2.3-rc.1+ci")
	t.Setenv("HF_APP_COMMIT", "abc1234")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	root := filepath.Join(t.TempDir(), "my project")
	if err := bundle.CreateProject(root, "example.org/hello", bundle.ProjectOptions{Preset: "minimal"}); err != nil {
		t.Fatal(err)
	}
	// A pre-existing command with no help metadata, a command called "help"
	// and a command whose public help text must survive Go source quoting.
	const source = `package app
import ("context"; "strings")

// Private note: never print this.
//hyperf:command ping
func Ping(_ context.Context, args []string) (string, error) { return strings.Join(args, "|"), nil }

//hyperf:command help
func Help(context.Context, []string) (string, error) { return "custom", nil }

//hyperf:command hello
//hf:summary Greet "everyone" 100% {{safe}}.
//hf:usage hello NAME
//hf:example hello "Go user"
func Hello(context.Context, []string) (string, error) { panic("unexpected command execution") }
`
	if err := os.WriteFile(filepath.Join(root, "modules", "app", "custom.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Generate(root, false); err != nil {
		t.Fatal(err)
	}
	mainFile := filepath.Join(root, "main.go")
	before, err := os.ReadFile(mainFile)
	if err != nil {
		t.Fatal(err)
	}

	// Overlay imports share the package block with the application's names.
	if err := os.WriteFile(filepath.Join(root, "globals.go"), []byte("package main\nvar debug bool\nconst path = \"/api\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// The virtual build input must never shadow a user's file.
	collision := filepath.Join(root, appHelpFile)
	const occupied = "package main\n// belongs to user\n"
	if err := os.WriteFile(collision, []byte(occupied), 0600); err != nil {
		t.Fatal(err)
	}
	if err := buildProject([]string{root}); err == nil || !strings.Contains(err.Error(), appHelpFile) {
		t.Fatalf("source collision: %v", err)
	}
	if got, err := os.ReadFile(collision); err != nil || string(got) != occupied {
		t.Fatal("existing source changed")
	}
	if err := os.Remove(collision); err != nil {
		t.Fatal(err)
	}
	if err := buildProject([]string{root}); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(mainFile); err != nil || !bytes.Equal(before, after) {
		t.Fatal("changed main.go")
	}
	if _, err := os.Lstat(collision); !os.IsNotExist(err) {
		t.Fatalf("unexpected build input in project: %v", err)
	}

	bin := filepath.Join(root, "dist", "app")
	empty := t.TempDir()
	invoke := func(offline bool, args ...string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = root
		cmd.Env = []string{"HF_ENV=local"}
		if offline {
			cmd.Dir = empty
			cmd.Env = []string{"HF_ENV=production", "HF_CONFIG_DIR=" + filepath.Join(empty, "missing"), "HF_HTTP_ADDR=invalid"}
		}
		var out, diagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		if err := cmd.Run(); err != nil && (ctx.Err() != nil || cmd.ProcessState == nil) {
			t.Fatalf("%q: %v", args, err)
		}
		return out.String(), diagnostic.String(), cmd.ProcessState.ExitCode()
	}
	for _, name := range []string{"version", "--version"} {
		out, diag, code := invoke(true, name, "--json")
		var v hfBuildVersion
		if code != 0 || diag != "" || json.Unmarshal([]byte(out), &v) != nil ||
			v.Application != "hello" || v.Version != "1.2.3-rc.1+ci" || v.Commit != "abc1234" ||
			v.Framework != "local" || v.CLI != cliVersion() || v.Go == "" || v.Platform == "" || strings.Contains(out, root) {
			t.Fatalf("build version: %d %q %q", code, out, diag)
		}
		if out, diag, code := invoke(true, name); code != 0 || diag != "" || !strings.Contains(out, "Commit: abc1234") {
			t.Fatal(out, diag, code)
		}
	}
	for _, args := range [][]string{{"list", "--bad"}, {"version", "--bad"}, {"--version", "extra"}, {"--help", "--invalid"}} {
		if out, diag, code := invoke(true, args...); code == 0 || diag == "" || out != "" {
			t.Fatal(args, out, diag, code)
		}
	}
	for _, flag := range []string{"--help", "-h"} {
		for name, parts := range map[string][]string{
			"":         {"Usage:", "serve [address]", "app info", "app preflight", "hello", "help", "ping"},
			"serve":    {"app serve [address]", "HF_HTTP_ADDR", "http.addr", "127.0.0.1:19503"},
			"hello":    {`Greet "everyone" 100% {{safe}}.`, "app hello NAME", `app hello "Go user"`},
			"ping":     {"app ping [ARG...]", "app ping -- --help"},
			"app info": {"Show the application name", "app app info"},
		} {
			args := []string{flag}
			if name != "" {
				args = append(strings.Fields(name), flag)
			}
			out, diag, code := invoke(true, args...)
			if code != 0 || diag != "" || strings.Contains(out, "LISTEN") || strings.Contains(out, "Private note") {
				t.Fatalf("%v: %d %q %q", args, code, out, diag)
			}
			rest := out
			for _, part := range parts {
				var found bool
				_, rest, found = strings.Cut(rest, part)
				if !found {
					t.Fatalf("%v: missing or misordered %q in %q", args, part, out)
				}
			}
		}
		if out, diag, code := invoke(true, "missing", flag); out != "" || code <= 0 || !strings.Contains(diag, `unknown command "missing"`) {
			t.Fatalf("unknown: %d %q %q", code, out, diag)
		}
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"ping", "--", flag}, flag},
			{[]string{"ping", "text", flag}, "text|" + flag},
			{[]string{"ping", flag, "text"}, flag + "|text"},
			{[]string{"ping", "--", flag, "text"}, flag + "|text"},
			{[]string{"ping", "--", "value"}, "value"},
			{[]string{"help"}, "custom"},
		} {
			if out, diag, code := invoke(false, tc.args...); code != 0 || diag != "" || out != tc.want+"\n" {
				t.Fatalf("%v: %d %q %q", tc.args, code, out, diag)
			}
		}
	}
	for _, args := range [][]string{{"--help", "--json"}, {"-h", "--json"}, {"list", "--json"}} {
		out, diag, code := invoke(true, args...)
		var info struct {
			Commands []struct{ Name, Summary, Usage, Example string }
		}
		if code != 0 || diag != "" || json.Unmarshal([]byte(out), &info) != nil {
			t.Fatalf("%v: %d %q %q", args, code, out, diag)
		}
		var names []string
		for _, c := range info.Commands {
			names = append(names, c.Name)
			if c.Usage == "" || c.Name == "ping" && c.Usage != "ping [ARG...]" {
				t.Fatalf("%+v", c)
			}
		}
		if strings.Join(names, ",") != "serve,app info,app preflight,describe routes,hello,help,list,ping,version" || strings.Contains(out, "Private note") {
			t.Fatalf("help JSON: %q", out)
		}
	}
	for _, tc := range []struct {
		args   []string
		want   string
		status int
	}{
		{[]string{"describe", "routes"}, "GET /healthz\nGET /readyz\n", 0},
		{[]string{"describe", "routes", "--json"}, `[{"method":"GET","path":"/healthz"},{"method":"GET","path":"/readyz"}]` + "\n", 0},
		{[]string{"describe", "routes", "--method", "get", "--path=/readyz/"}, "GET /readyz\n", 0},
		{[]string{"describe", "routes", "--method=post", "--json"}, "[]\n", 0},
		{[]string{"describe", "routes", "--path", "/health", "--json"}, "[]\n", 0},
		{[]string{"describe", "routes", "--path", "/"}, "GET /healthz\nGET /readyz\n", 0},
		{[]string{"describe", "routes", "--path", "/healthz", "--path", "/readyz"}, "", 1},
		{[]string{"describe", "routes", "--method", "--json"}, "", 1},
		{[]string{"describe", "routes", "--path", "relative"}, "", 1},
		{[]string{"describe", "routes", "."}, "", 1},
		{[]string{"describe", "routes", "--bad"}, "", 1},
	} {
		out, diag, code := invoke(true, tc.args...)
		if out != tc.want || code != tc.status || (diag == "") != (code == 0) {
			t.Fatalf("%v: %d %q %q", tc.args, code, out, diag)
		}
	}
	if out, diag, code := invoke(true, "describe", "routes", "-h"); code != 0 || diag != "" || !strings.Contains(out, "describe routes [--method METHOD] [--path PREFIX] [--json]") {
		t.Fatalf("route help: %d %q %q", code, out, diag)
	}
	for _, args := range [][]string{nil, {"serve"}, {"ping", "ordinary"}} {
		if out, diag, code := invoke(true, args...); code <= 0 || diag == "" || strings.Contains(out, "Usage:") {
			t.Fatalf("expected normal startup for %q: %d %q %q", args, code, out, diag)
		}
	}
}

// An existing application can already own this name. It must retain both
// its implementation and its own help, including the literal flag escape.
func TestBuiltAppCustomRoutesCommand(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	root := filepath.Join(t.TempDir(), "custom")
	if err := bundle.CreateProject(root, "example.org/custom", bundle.ProjectOptions{Preset: "minimal"}); err != nil {
		t.Fatal(err)
	}
	const src = `package app
import ("context"; "strings")
//hyperf:command version
func MyVersion(_ context.Context,args []string)(string,error){return "user:"+strings.Join(args,"|"),nil}
//hyperf:command describe routes
//hf:summary My own routes.
func MyRoutes(_ context.Context,args []string)(string,error){return "custom:"+strings.Join(args,"|"),nil}
`
	if err := os.WriteFile(filepath.Join(root, "modules/app/custom.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Generate(root, false); err != nil {
		t.Fatal(err)
	}
	if err := buildProject([]string{root}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"version", "--version"} {
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "dist/app"), name, "--json")
		cmd.Dir = root
		cmd.Env = []string{"HF_ENV=local"}
		out, err := cmd.Output()
		if err != nil || name == "version" && string(out) != "user:--json\n" || name == "--version" && !json.Valid(out) {
			t.Fatalf("version precedence %s: %q, %v", name, out, err)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "custom:\n"}, {[]string{"--json"}, "custom:--json\n"}, {[]string{"--", "--help"}, "custom:--help\n"}, {[]string{"--help"}, "My own routes.\n"},
	} {
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "dist/app"), append([]string{"describe", "routes"}, tc.args...)...)
		cmd.Dir = root
		cmd.Env = []string{"HF_ENV=local"}
		if b, err := cmd.CombinedOutput(); err != nil || !strings.HasPrefix(string(b), tc.want) {
			t.Fatalf("%q: %s %v", tc.args, b, err)
		}
	}
}

func TestApplicationQueryPaths(t *testing.T) {
	q := hfQuery{Commands: []hfCommand{
		{Name: "help", Builtin: true}, {Name: "list", Builtin: true},
		{Name: "report", Usage: "report [ARG...]"},
		{Name: "report daily", Usage: "report daily TEXT"},
	}}
	call := func(legacy bool, args ...string) ([]string, string) {
		t.Helper()
		var out bytes.Buffer
		argv, err := q.dispatch(&out, append([]string{"app"}, args...), hfBuildVersion{}, legacy)
		if err != nil {
			t.Fatal(args, err)
		}
		return argv, out.String()
	}
	_, help := call(false, "help", "report", "daily")
	if _, flag := call(false, "report", "daily", "-h"); flag != help || !strings.Contains(help, "report daily TEXT") {
		t.Fatal(flag, help)
	}
	_, list := call(false, "list", "--json")
	if _, flag := call(false, "--help", "--json"); flag != list || !json.Valid([]byte(list)) {
		t.Fatal(flag, list)
	}
	for _, tc := range []struct{ input, want []string }{
		{[]string{"report", "daily", "--", "--help"}, []string{"app", "report daily", "--help"}},
		{[]string{"report", "--", "daily"}, []string{"app", "report", "daily"}},
		{[]string{"report", "daily", "a b", "--"}, []string{"app", "report daily", "a b", "--"}},
	} {
		if argv, out := call(true, tc.input...); out != "" || !slices.Equal(argv, tc.want) {
			t.Fatal(argv, out)
		}
		if argv, out := call(false, tc.input...); out != "" || !slices.Equal(argv, append([]string{"app"}, tc.input...)) {
			t.Fatal(argv, out)
		}
	}
}

func TestReleaseIdentifiers(t *testing.T) {
	for _, id := range []string{"invalid\nvalue", "\x1b[31m", "/private/path", strings.Repeat("a", 129)} {
		t.Setenv("HF_APP_VERSION", id)
		if _, err := releaseID("HF_APP_VERSION"); err == nil || strings.Contains(err.Error(), id) {
			t.Fatalf("invalid identifier: %v", err)
		}
	}
	t.Setenv("HF_APP_VERSION", "")
	if v, err := releaseID("HF_APP_VERSION"); err != nil || v != "unknown" {
		t.Fatal(v, err)
	}
}
