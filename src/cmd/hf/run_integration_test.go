package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunApplicationCLI(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	t.Setenv("HF_ENV", "local")
	hf := filepath.Join(t.TempDir(), "hf.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", hf, ".").CombinedOutput(); err != nil {
		t.Fatalf("build hf: %v\n%s", err, out)
	}

	root := filepath.Join(t.TempDir(), "app with spaces")
	if err := run([]string{"new", "--preset", "minimal", root, "example.org/demo"}); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "modules", "app")
	const probe = `package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/hyperf/hf/src/web"
)

//hyperf:command list
func Probe(_ context.Context, args []string) (string, error) {
	if _, err := os.Stat("go.mod"); err != nil {
		return "", err
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", err
	}
	fmt.Printf("%q %s", args, input)
	fmt.Fprintln(os.Stderr, "from app")
	os.Exit(37)
	return "", nil
}

//hyperf:route GET /pid
func PID(_ *http.Request) (web.Response, error) {
	return web.Text(200, fmt.Sprint(os.Getpid())), nil
}
`
	if err := os.WriteFile(filepath.Join(nested, "probe.go"), []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"make", "command", "ping", root}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"build", root}); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(root, "dist")
	before := discoverySnapshot(t, dist)
	tmp := t.TempDir()
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	command := func(t *testing.T, dir string, args ...string) *exec.Cmd {
		t.Helper()
		t.Cleanup(func() {
			if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
				t.Errorf("temporary files after %q: %v, %v", args, files, err)
			}
			if !maps.Equal(before, discoverySnapshot(t, dist)) {
				t.Errorf("%q changed the deployment", args)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, hf, args...)
		cmd.Dir = dir
		if runtime.GOOS != "windows" {
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		}
		cmd.WaitDelay = 15 * time.Second
		cmd.Env = append(cmd.Environ(), "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp, "GOTMPDIR="+tmp,
			"GOPROXY=off", "HF_HTTP_ADDR="+occupied.Addr().String())
		return cmd
	}

	for _, tc := range []struct {
		name, dir      string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"explicit", root, []string{"run", "ping", "hello world"}, 0, "ping: hello world\n", ""},
		{"literal", nested, []string{"run", "ping", "--", "--help"}, 0, "ping: --help\n", ""},
		{"collision", nested, []string{"run", "list", "--json", "two words", ""}, 37, "[\"--json\" \"two words\" \"\"] pipe\n", "from app\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := command(t, tc.dir, tc.args...)
			cmd.Stdin = strings.NewReader("pipe\n")
			var out, diag bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &diag
			err := cmd.Run()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || out.String() != tc.stdout || diag.String() != tc.stderr {
				t.Fatalf("%q: %v, stdout %q, stderr %q", tc.args, err, out.String(), diag.String())
			}
		})
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"application help", []string{"run", "--help"}, "ping"},
		{"grouped command", []string{"run", "app", "info"}, "name=app"},
		{"grouped help", []string{"run", "help", "app", "info"}, "app app info"},
		{"filtered routes", []string{"run", "describe", "routes", "--path", "/healthz"}, "GET /healthz"},
		{"serve help", []string{"run", "serve", "-h"}, "serve [address]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := command(t, nested, tc.args...).Output()
			if err != nil || !bytes.Contains(out, []byte(tc.want)) {
				t.Fatalf("%q: %v, stdout %q", tc.args, err, out)
			}
		})
	}

	t.Run("interrupt", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("os.Process.Signal does not support os.Interrupt on Windows")
		}
		// The explicit address must override the occupied HF_HTTP_ADDR.
		interruptRunServer(t, command(t, nested, "serve", "127.0.0.1:0"))
	})
	t.Run("cancel build", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("test uses a shell to hold the final go build")
		}
		dir := t.TempDir()
		tool, err := exec.LookPath("go")
		if err != nil {
			t.Fatal(err)
		}
		// Only pause the final compilation. The real checker and overlay
		// must finish first, leaving their files under the private directory.
		const script = `#!/bin/sh
for arg in "$@"; do
	case "$arg" in
		-overlay=*) echo "$$" > "$BUILD_PID"; exec sleep 40 ;;
	esac
done
exec "$REAL_GO" "$@"
`
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		cmd := command(t, nested, "run", "ping", "hello")
		file := filepath.Join(dir, "pid")
		cmd.Env = append(cmd.Env, "REAL_GO="+tool, "BUILD_PID="+file, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
				_ = cmd.Wait()
			}
		}()
		deadline := time.Now().Add(30 * time.Second)
		var pid int
		for pid == 0 && time.Now().Before(deadline) {
			b, _ := os.ReadFile(file)
			_, _ = fmt.Sscan(string(b), &pid)
			time.Sleep(10 * time.Millisecond)
		}
		if pid < 2 {
			t.Fatal("compiler did not start")
		}
		child, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		defer child.Release()
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 130 {
			t.Fatalf("expected exit 130 on cancellation: %v", err)
		}
		for range 100 {
			if child.Signal(syscall.Signal(0)) != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = child.Kill()
		t.Fatal("compiler survived cancellation")
	})
	failure := func(name, want string, args ...string) {
		t.Run(name, func(t *testing.T) {
			cmd := command(t, root, args...)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			out, err := cmd.Output()
			if err == nil || len(out) != 0 || diag.Len() == 0 || !strings.Contains(diag.String(), want) {
				t.Fatalf("%q: %v, stdout %q, stderr %q", args, err, out, diag.String())
			}
		})
	}
	failure("no command", "usage: hf run", "run")
	failure("extra address", "usage: hf serve", "serve", ":0", ":1")
	failure("unknown tool", "", "ping", "hello")
	failure("startup", occupied.Addr().String(), "serve")
	if err := os.WriteFile(filepath.Join(root, "broken.go"), []byte("package main\nvar _ = missingFromBuild\n"), 0600); err != nil {
		t.Fatal(err)
	}
	failure("compile", "missingFromBuild", "run", "ping", "hello")
}

func interruptRunServer(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			_ = cmd.Wait()
		}
	}()
	timeout := time.AfterFunc(45*time.Second, func() { _ = stdout.Close() })
	defer timeout.Stop()
	var status, addr string
	if _, err := fmt.Fscanln(stdout, &status, &addr); err != nil || status != "LISTEN" {
		t.Fatalf("serve: %q %q, %v", status, addr, err)
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/pid")
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	_, err = fmt.Fscan(resp.Body, &pid)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || pid <= 1 || pid == cmd.Process.Pid {
		t.Fatalf("unexpected server PID %d: %v", pid, err)
	}
	app, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Release()
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	if app.Signal(syscall.Signal(0)) == nil {
		_ = app.Kill()
		t.Fatal("application survived Ctrl+C")
	}
	if err != nil {
		t.Fatalf("graceful stop: %v", err)
	}
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("port not released: %v", err)
	}
	rebound.Close()
}
