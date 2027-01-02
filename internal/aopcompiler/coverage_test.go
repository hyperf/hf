package aopcompiler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectCoverage(t *testing.T) {
	o := Overlay{sites: []coverSite{
		{"app/app.go", "lib/app.go.0.hf-aop", coverPoint{4, 9}, coverPoint{6, 4}},
		{"app/api/app.go", "lib/app.go.1.hf-aop", coverPoint{4, 9}, coverPoint{4, 100}},
	}}
	const raw = `app/app.go:4.24,5.9 1 0
app/app.go:5.9,6.3 2 0
app/app.go:8.11,8.30 1 1
lib/app.go:4.24,5.9 1 0
lib/app.go.0.hf-aop:14.22,15.10 1 1
lib/app.go.0.hf-aop:15.10,16.3 2 1
app/api/app.go:4.31,4.60 1 0
lib/app.go.1.hf-aop:4.0,4.0 1 1
lib/app.go.0.hf-aop:14.22,15.10 1 1
lib/app.go.0.hf-aop:15.10,16.3 2 0
app/app.go:4.24,5.9 1 0
app/app.go:5.9,6.3 2 0
`
	for _, mode := range []string{"set", "count", "atomic"} {
		header := "mode: " + mode + "\n"
		count := 2
		if mode == "set" {
			count = 1
		}
		want := header + fmt.Sprintf(`app/app.go:4.24,5.9 1 %d
app/app.go:5.9,6.3 2 1
app/app.go:8.11,8.30 1 1
lib/app.go:4.24,5.9 1 0
app/api/app.go:4.31,4.60 1 1
`, count)
		got, err := o.projectCoverage([]byte(header + raw))
		if err != nil || string(got) != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", mode, err, got, want)
		}
	}
	const (
		local   = "app/app.go:4.24,5.9 1 0\n"
		target  = "lib/app.go:4.24,5.9 1 1\n"
		virtual = "lib/app.go.0.hf-aop:14.22,15.10 1 1\n"
	)
	for input, want := range map[string]string{local: local, target + virtual: target} {
		got, err := o.projectCoverage([]byte("mode: set\n" + input))
		if err != nil || string(got) != "mode: set\n"+want {
			t.Errorf("partial selection: %v\n%s", err, got)
		}
	}
}

func TestCoverProfileExistingFile(t *testing.T) {
	o := Overlay{tmp: t.TempDir(), sites: []coverSite{{"app/f.go", "lib/f.go.0.hf-aop", coverPoint{4, 9}, coverPoint{6, 4}}}}
	dir := t.TempDir()
	dest := filepath.Join(dir, "existing.out")
	if err := os.WriteFile(dest, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	tmp, publish := o.CoverProfile(dir, "existing.out", "")
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("mode: set\napp/f.go:4.20,5.9 1 0\nlib/f.go.0.hf-aop:12.1,12.9 2 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(); err == nil {
		t.Fatal("expected changed block to be rejected")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "saved" {
		t.Fatalf("previous profile: %q %v", data, err)
	}
}

func TestBindingLineInString(t *testing.T) {
	o := Overlay{Origins: map[string]string{"app/file.go": "/src/app/file.go"}}
	const text = "var _ = `a\n//line app/file.go:3:1\nb`\n"
	got := o.restoreBindingLines([]byte("//line app/file.go:3:1\n" + text))
	if string(got) != "//line /src/app/file.go:3:1\n"+text {
		t.Fatalf("%s", got)
	}
}
