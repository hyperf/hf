package main

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperf/hf"
)

func TestPatchRequestGenerator(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "")
	root := filepath.Join(t.TempDir(), "demo")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(hf.CreateProject(root, "example.org/demo", hf.ProjectOptions{Preset: "minimal"}))
	must(run([]string{"generate", root}))
	var help bytes.Buffer
	must(writeHelp(&help, []string{"make", "request"}))
	if !strings.Contains(help.String(), "--patch") {
		t.Fatal("missing PATCH option in request help")
	}

	before := discoverySnapshot(t, root)
	for _, args := range [][]string{
		{"request", "--patch"}, {"request", "--patch", "../bad", root},
		{"request", "--patch", "--patch", root}, {"request", "edit", "--patch", root},
		{"request", "--patch", "edit", root, "extra"}, {"listener", "--patch", "edit", root},
	} {
		if err := run(append([]string{"make"}, args...)); err == nil {
			t.Fatalf("accepted invalid arguments %q", args)
		}
	}
	if !maps.Equal(before, discoverySnapshot(t, root)) {
		t.Fatal("invalid arguments changed the project")
	}

	// Simulate a runtime with BindJSON but no exported Optional type.
	optional := filepath.Join(root, "framework", "web", "optional.go")
	code, err := os.ReadFile(optional)
	must(err)
	must(os.WriteFile(optional, bytes.ReplaceAll(code, []byte("Optional"), []byte("privateOptional")), 0600))
	must(run([]string{"make", "request", "note", root}))
	before = discoverySnapshot(t, root)
	if err := run([]string{"make", "request", "--patch", "--pkg", "edits", "edit", root}); err == nil || !strings.Contains(err.Error(), "web.Optional") {
		t.Fatalf("missing dependency diagnostic: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "modules", "edits")); !os.IsNotExist(err) || !maps.Equal(before, discoverySnapshot(t, root)) {
		t.Fatal("unsupported runtime changed the project")
	}
	must(os.WriteFile(optional, code, 0600))
	args := []string{"make", "request", "--patch", "edit", root}
	must(run(args))
	before = discoverySnapshot(t, root)
	for _, duplicate := range [][]string{args, {"make", "request", "edit", root}, {"make", "request", "--patch", "note", root}} {
		if err := run(duplicate); !errors.Is(err, os.ErrExist) || !maps.Equal(before, discoverySnapshot(t, root)) {
			t.Fatalf("overlapping request module %q: %v", duplicate, err)
		}
	}
	must(run([]string{"check", root}))
	must(os.WriteFile(filepath.Join(root, "modules", "request_edit", "entry_test.go"), []byte(patchRequestTest), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-mod=readonly", "-count=1", "./modules/request_edit")
	cmd.Dir = root
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test generated request: %v\n%s", err, data)
	}
}

const patchRequestTest = `package request_edit

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperf/hf/validation"
)

func TestBind(t *testing.T) {
	request := func(body string) *http.Request {
		r := httptest.NewRequest("PATCH", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	if _, err := Bind(request("{}"), nil); !errors.Is(err, validation.ErrUnauthorized) {
		t.Fatal("nil policy must deny access", err)
	}
	for _, n := range []int{0, 500, 501} {
		value := strings.Repeat("界", n)
		edit, err := Bind(request("{\"remark\":\"" + value + "\"}"), validation.Allow)
		if n <= 500 {
			if v, ok := edit.Remark.Get(); err != nil || !ok || v == nil || *v != value {
				t.Fatal("expected the supplied remark", n, err)
			}
			continue
		}
		var fields *validation.Errors
		if !errors.As(err, &fields) || len(fields.Fields["remark"]) != 1 || fields.Fields["remark"][0] != "length" || edit != (Input{}) {
			t.Fatal("expected a field validation error and no partial input", err)
		}
	}
}
`
