package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperf/hf/weaving"
)

func TestAOPCheck(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTestFile(t, dir, "go.mod", fmt.Sprintf("module example.org/shop\n\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\nreplace github.com/hyperf/hf => %q\n", filepath.ToSlash(root)))
	writeTestFile(t, dir, "shop.go", "package shop\nfunc init(){ panic(\"must never run\") }\n")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	check := func(ok bool, args ...string) string {
		t.Helper()
		before := discoverySnapshot(t, dir)
		cmd := exec.CommandContext(t.Context(), bin, append([]string{"-test.run=^TestDiscoveryCLIHelper$", "--", "aop", "check"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "HF_DISCOVERY_HELPER=1", "GORACE=atexit_sleep_ms=0")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if (err == nil) != ok || stderr.Len() != 0 || !ok && cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("check %q: err=%v stdout=%s stderr=%s", args, err, out, stderr.String())
		}
		if !maps.Equal(before, discoverySnapshot(t, dir)) {
			t.Fatalf("modified project during %q", args)
		}
		return string(out)
	}
	has := func(out string, want ...string) {
		t.Helper()
		for _, s := range want {
			if !strings.Contains(out, s) {
				t.Fatalf("missing %q in %s", s, out)
			}
		}
	}
	has(check(true, "--strict", "--json"), `"ok":true`, `"weave":[]`, `"compile":[]`, `"diagnostics":[]`)
	has(check(true), "No AOP bindings")
	for _, bad := range [][]string{{"--strict", "--strict"}, {"--json", "--json"}, {"--fix"}, {".", "other"}, {""}, {"shop.go"}} {
		if got := discoveryQuery(t, dir, false, append([]string{"aop", "check"}, bad...)...); !strings.Contains(got, "usage: hf aop check") {
			t.Fatal(got)
		}
	}
	has(check(false, "--json", "./does-not-exist/..."), `"ok":false`, `"code":"analysis"`)
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	has(check(false, "--json", "./empty/..."), "no packages")
	has(check(false, "--json", "fmt"), "main module")
	t.Setenv("GOFLAGS", "-toolexec=unexpected")
	has(check(false, "--json"), "unsupported GOFLAGS")
	t.Setenv("GOFLAGS", "")
	sub := filepath.Join(dir, "catalog")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "internal/acceptance/testdata/guide/reader.go"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, sub, "reader.go", string(src))
	has(check(false, "--json"), `"state":"missing"`, "catalog/zz_hyperf_weave.gen.go", "hf generate")
	if err := weaving.Generate(sub, false); err != nil {
		t.Fatal(err)
	}
	has(check(true, "--strict"), "Reader.ReadOne", "self.audit", "current")
	protected := `package shop
import (
	"context"
	alias "github.com/hyperf/hf/aop"
)
func Read(key string) (string,error) { return key,nil }
func guard(_ context.Context, p alias.Point) error { return p.Proceed() }
var _ = alias.Require(alias.Weave(Read, alias.WithAspect(alias.Func(guard)), alias.WithPriority(10)))
`
	writeTestFile(t, dir, "policy.go", protected)
	optional := "//go:build audit\n\npackage shop\nimport (\n\t\"context\"\n\talias \"github.com/hyperf/hf/aop\"\n)\ntype AuditMark struct{}\nfunc audit(_ context.Context, p alias.Point) error { return p.Proceed() }\nvar _ = alias.OnAnnotation[AuditMark](alias.Func(audit), alias.WithPriority(50))\n//hyperf:annotation AuditMark\nfunc Write(key string) {}\n"
	writeTestFile(t, dir, "audit.go", optional)
	writeTestFile(t, dir, "ignored_test.go", strings.TrimPrefix(optional, "//go:build audit\n\n"))
	report := check(true, "--strict", "--json")
	if repeated := check(true, "--strict", "--json"); repeated != report {
		t.Fatalf("nondeterministic report %s vs %s", report, repeated)
	}
	type entry struct {
		Target, Advice, Source, File string
		Line, Priority               int
		Required                     bool
	}
	var data struct {
		OK, Strict bool
		Packages   int
		Weave      []struct {
			State, Package string
			Bindings       []entry
		}
		Compile []entry
	}
	if err := json.Unmarshal([]byte(report), &data); err != nil {
		t.Fatal(err)
	}
	if !data.OK || !data.Strict || data.Packages != 2 || len(data.Weave) != 1 || data.Weave[0].Package != "example.org/shop/catalog" || data.Weave[0].State != "current" || len(data.Weave[0].Bindings) != 3 || len(data.Compile) != 1 {
		t.Fatal(report)
	}
	chain := data.Weave[0].Bindings
	if chain[0].Target != "Reader.ReadOne" || chain[0].Priority != 100 || chain[1].Priority != 10 || chain[0].File != "catalog/reader.go" || chain[0].Line <= 0 {
		t.Fatal(report)
	}
	if item := data.Compile[0]; !item.Required || item.Target != "Read" || item.Advice != "guard" || item.Priority != 10 || item.Source != "weave" || item.File != "policy.go" || item.Line != 8 {
		t.Fatal(report)
	}
	t.Setenv("GOFLAGS", "-tags=audit")
	has(check(true, "--json"), `"level":"warning"`, `"source":"directive"`, "optional_binding")
	has(check(false, "--strict", "--json"), `"level":"error"`, "optional_binding", `"required":false`)
	has(check(true, "--strict", "--json", "./catalog"), `"compile":[]`)
	t.Setenv("GOFLAGS", "")
	writeTestFile(t, dir, "policy.go", strings.Replace(protected, "alias.Require(alias.Weave(Read, alias.WithAspect(alias.Func(guard)), alias.WithPriority(10)))", "alias.Weave(Read, alias.WithAspect(alias.Func(guard)), alias.WithPriority(10))", 1))
	has(check(true, "."), "optional", "guard", "hf test")
	has(check(false, "--strict", "."), "optional_binding", "aop.Require")
	writeTestFile(t, dir, "policy.go", strings.Replace(protected, "alias.WithAspect(alias.Func(guard))", "alias.WithAspect(alias.Func(guard), alias.Func(guard))", 1))
	has(check(false, "--json"), `"ok":false`, "duplicate aspect")
	writeTestFile(t, dir, "policy.go", protected)
	writeTestFile(t, sub, "zz_hyperf_weave.gen.go", "// Code generated by hf weaving. DO NOT EDIT.\npackage catalog\n")
	has(check(false, "--strict", "--json"), `"state":"stale"`, "hf generate")
	// A stale package clause must not mask the underlying wrapper diagnosis.
	writeTestFile(t, sub, "zz_hyperf_weave.gen.go", "// Code generated by hf weaving. DO NOT EDIT.\nbroken header\n")
	has(check(false, "--json"), `"state":"stale"`, `"compile_checked":false`, "hf generate")
	writeTestFile(t, sub, "zz_hyperf_weave.gen.go", "// Code generated by hf weaving. DO NOT EDIT.\npackage previous\n")
	writeTestFile(t, sub, "reader.go", "package catalog\n")
	has(check(false, "--json"), `"state":"orphan"`, "build tags", "catalog/zz_hyperf_weave.gen.go")
	writeTestFile(t, sub, "zz_hyperf_weave.gen.go", "package catalog\n")
	has(check(false, "--json"), "unrecognized")
	if err := os.Mkdir(filepath.Join(dir, "client.go"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "client.go/client.go", "package client\n")
	has(check(true, "--json", "./client.go"), `"ok":true`)
}
