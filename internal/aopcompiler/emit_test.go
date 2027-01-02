package aopcompiler

import (
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrameContinuations(t *testing.T) {
	recv := []types.Type{types.Typ[types.Int]}
	for _, tc := range []struct {
		h    hook
		want string
	}{
		{hook{}, "Start(&meta, out.written[:], next)"},
		{hook{setContext: true}, "Start(&meta, out.written[:], next)"},
		{hook{receivers: recv}, "StartFull(&meta, recv, out.written[:], next, nil, nil)"},
		{hook{receivers: recv, setContext: true}, "StartFull(&meta, recv, out.written[:], next, nil, nil)"},
		{hook{proceedContext: true}, "StartFull(&meta, nil, out.written[:], nil, ctx, next)"},
		{hook{receivers: recv, proceedContext: true}, "StartFull(&meta, recv, out.written[:], nil, ctx, next)"},
		{hook{proceedContext: true, setContext: true}, "StartContext(&meta, nil, out.written[:], &ctx, next)"},
		{hook{receivers: recv, proceedContext: true, setContext: true}, "StartContext(&meta, recv, out.written[:], &ctx, next)"},
	} {
		w := wrapper{generator: &generator{}, rt: "rt", receiver: "recv", ctx: "ctx", metaName: "meta"}
		w.start(tc.h, "frame", "next", "out")
		if got, want := w.body.String(), "frame := rt."+bridgePrefix+tc.want+"\ndefer frame.Close()\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	// Dynamic fallback chooses StartContext when target has context, StartFull otherwise.
	ctxSig := types.NewSignatureType(nil, nil, nil,
		types.NewTuple(types.NewVar(0, nil, "ctx", types.NewNamed(types.NewTypeName(0, types.NewPackage("context", "context"), "Context", nil), types.NewInterfaceType(nil, nil), nil))),
		nil, false)
	plainSig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	for _, tc := range []struct {
		name string
		sig  *types.Signature
		recv string
		want string
	}{
		{"ctx_method", ctxSig, "recv", "StartContext(&meta, recv, out.written[:], &ctx, next, rt.HF_AOP_Bridge_Input(\"ctx\", &arg0))"},
		{"ctx_func", ctxSig, "", "StartContext(&meta, nil, out.written[:], &ctx, next, rt.HF_AOP_Bridge_Input(\"ctx\", &arg0))"},
		{"plain_method", plainSig, "recv", "StartFull(&meta, recv, out.written[:], nil, ctx, next)"},
		{"plain_func", plainSig, "", "StartFull(&meta, nil, out.written[:], nil, ctx, next)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := wrapper{
				generator: &generator{},
				target:    target{sig: tc.sig, original: tc.sig},
				args:      []string{"arg0"},
				rt:        "rt",
				receiver:  tc.recv,
				ctx:       "ctx",
				metaName:  "meta",
			}
			w.start(hook{dynamic: true, dynamicReason: "ext.Log"}, "frame", "next", "out")
			if got, want := w.body.String(), "frame := rt."+bridgePrefix+tc.want+"\ndefer frame.Close()\n"; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// Exercise the compiler proxy in a separate application. The build driver
// supplies the generated wrappers’ runtime import.
func TestGeneratedWrappers(t *testing.T) {
	if testing.Short() {
		t.Skip("requires child Go builds")
	}
	dir := t.TempDir()
	testModule(t, dir)
	if err := os.CopyFS(dir, os.DirFS("testdata/woven")); err != nil {
		t.Fatal(err)
	}
	hf := filepath.Join(dir, "hf.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", hf, "../../cmd/hf").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), hf, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	testArgs := []string{"go", "test", "-count=2", "-shuffle=on", "."}
	if raceEnabled {
		testArgs = []string{"go", "test", "-race", "-count=2", "-shuffle=on", "."}
	}
	if out, err := run(testArgs...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	explained, err := run("aop", "explain", ".", "DynamicSvc.Compute")
	if err != nil || !strings.Contains(explained, "dynamic (exthelper.DeferRead)") || strings.Count(explained, "dynamic (") != 1 {
		t.Fatalf("expected single dynamic marker in explain, got %v\n%s", err, explained)
	}
	out, err := run("aop", "preview", ".", "user.ReadA")
	if err != nil || !strings.Contains(out, ".Double[int](") || !strings.Contains(out, ".Process(") || strings.Contains(out, ".Weave(") {
		t.Fatalf("expected static calls, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "."+bridgePrefix+"Start") || strings.Contains(out, RuntimePath+"/") {
		t.Fatalf("wrappers must access the runtime through aop:\n%s", out)
	}
	for _, tc := range []struct{ field, expr, want string }{
		{"var p *ordered", "a.WithAspect(p)", "nil aspect p"},
		{"var f func() Flag", "a.WithAnnotation(f)", "nil annotation provider f"},
		{"var f func(a.Meta) Flag", "a.WithAnnotation(f)", "nil annotation provider f"},
	} {
		src := "package sample\nimport a \"github.com/hyperf/hf/aop\"\n" + tc.field + "\nvar _=a.Weave(guarded," + tc.expr + ")\n"
		if err := os.WriteFile(filepath.Join(dir, "nil.go"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := run("go", "test", "-count=1", "."); err == nil || !strings.Contains(out, "nil.go:4") || !strings.Contains(out, tc.want) {
			t.Fatalf("expected initialization diagnostic %q, got %v\n%s", tc.want, err, out)
		}
	}
}
