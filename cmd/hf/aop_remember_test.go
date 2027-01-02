package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cache loader may capture Point only while Remember and its synchronous
// forwarding path cannot hand the loader to a user-defined aspect.
func TestAOPRememberLoader(t *testing.T) {
	repo, hf := buildAOPCLI(t, "hf")
	dir := t.TempDir()
	writeTestFile(t, dir, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
`, filepath.ToSlash(repo)))
	if err := os.MkdirAll(filepath.Join(dir, "asp"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "asp"), "asp.go", `package asp
import ("context"; a "github.com/hyperf/hf/aop")
func Observe(_ context.Context, q a.Point) error { return q.Proceed() }
`)
	writeTestFile(t, dir, "main.go", `package main
import (
	"context"
	a "github.com/hyperf/hf/aop"
	"github.com/hyperf/hf/cache"
)
func run() string { return "ok" }
func trace(ctx context.Context, p a.Point) error {
	var store cache.Store
	// An empty key fails before any Redis I/O.
	_, _ = store.Remember(ctx, "", 0, func(context.Context) ([]byte, error) {
		return []byte(p.Meta().Method), nil
	})
	return p.Proceed()
}
var _ = a.Require(a.Weave(run, a.WithAspect(a.Func(trace))))
func main() { println(run()) }
`)
	runCmd(t, dir, "go", "list", "-mod=mod", "-deps", ".")
	for _, method := range []string{"", "Get", "Remember", "fill"} {
		if method != "" {
			writeTestFile(t, dir, "bind_cache.go", fmt.Sprintf(`package main
import ("example.org/app/asp"; a "github.com/hyperf/hf/aop")
var _ = a.Require(a.Weave(a.Match("Store.%s").In("github.com/hyperf/hf/cache"), a.WithAspect(a.Func(asp.Observe))))
`, method))
		}
		if method == "" || method == "Get" {
			runCmd(t, dir, hf, "aop", "check", "--strict", "./...")
			if got := strings.TrimSpace(runCmd(t, dir, hf, "go", "run", ".")); got != "ok" {
				t.Fatalf("binding %q: got %q", method, got)
			}
			continue
		}
		runCmdFail(t, dir, hf, "synchronous", "aop", "check", "--strict", "./...")
		runCmdFail(t, dir, hf, "synchronous", "go", "run", ".")
	}
}
