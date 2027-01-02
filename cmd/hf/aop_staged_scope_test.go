package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Temporary cover and cgo inputs share the package's compile action but
// belong to the Go work directory. They cannot establish module ownership.
func TestAOPStagedDependencyScope(t *testing.T) {
	repo, hf := buildAOPCLI(t, "hf")
	app, outside := t.TempDir(), t.TempDir()
	child, inside := filepath.Join(app, "child"), filepath.Join(app, "tmp")
	for _, dir := range []string{child, inside} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, app, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
require example.org/app/child v0.0.0
replace example.org/app/child => ./child
`, filepath.ToSlash(repo)))
	writeTestFile(t, child, "go.mod", "module example.org/app/child\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\n")
	writeTestFile(t, app, "main.go", `package main
import "example.org/app/child"
func main() { println(child.Read(2)) }
`)
	writeTestFile(t, app, "main_test.go", `package main
import ("example.org/app/child"; "testing")
func TestScope(t *testing.T) {
	if got := child.Read(2); got != 2 { t.Fatalf("unexpected dependency weaving: got %d, want 2", got) }
}
`)
	const src = `package child
import ("context"; "github.com/hyperf/hf/aop")
func Read(n int) int { return n }
func double(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", 2*aop.Arg[int](p, "n"))
	return p.Proceed()
}
var _ = aop.Weave(Read, aop.WithAspect(aop.Func(double)))
`
	t.Run("coverage", func(t *testing.T) {
		writeTestFile(t, child, "lib.go", src+fmt.Sprintf("// %q\n", app))
		t.Setenv("GOTMPDIR", inside)
		runCmd(t, app, hf, "test", "-coverpkg=./...", "-count=1", "./...")
	})
	t.Run("cgo", func(t *testing.T) {
		if strings.TrimSpace(runCmd(t, repo, "go", "env", "CGO_ENABLED")) != "1" {
			t.Skip("cgo disabled")
		}
		writeTestFile(t, child, "c.go", "package child\nimport \"C\"\nvar _ C.int\n")
		// The child imports aop, so an incorrectly woven build could
		// succeed and cache 4. Force a fresh action for each order.
		for _, order := range [][]string{{inside, outside}, {outside, inside}} {
			writeTestFile(t, child, "lib.go", src+fmt.Sprintf("// %q\n", order[0]))
			for _, tmp := range order {
				t.Setenv("GOTMPDIR", tmp)
				if got := strings.TrimSpace(runCmd(t, app, hf, "go", "run", ".")); got != "2" {
					t.Errorf("order %v, GOTMPDIR=%s: got %q, want 2", order, tmp, got)
				}
			}
		}
	})
}
