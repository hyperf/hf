package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAOPNamedFileScope(t *testing.T) {
	repo, hf := buildAOPCLI(t, "hf")
	app := t.TempDir()
	child := filepath.Join(app, "child")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, app, "go.mod", fmt.Sprintf(`module example.org/app
go 1.26.0
require github.com/hyperf/hf v0.0.0
replace github.com/hyperf/hf => %q
require example.org/app/child v0.0.0
replace example.org/app/child => ./child
`, filepath.ToSlash(repo)))
	writeTestFile(t, child, "go.mod", "module example.org/app/child\ngo 1.26.0\n")

	const src = `package main
import ("context"; "github.com/hyperf/hf/aop")
func Read(n int) int { return n }
func main() { println(Read(2)) }
func double(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "n", 2*aop.Arg[int](p, "n"))
	return p.Proceed()
}
var _ = aop.Weave(Read, aop.WithAspect(aop.Func(double)))
`
	const parentFile, childFile = "main.go", "./child/main.go"
	check := func(t *testing.T, file, want string) {
		t.Helper()
		if got := strings.TrimSpace(runCmd(t, app, hf, "go", "run", "-trimpath", file)); got != want {
			t.Errorf("%s: got %q, want %q", file, got, want)
		}
	}

	// A runtime overlay staged inside the parent cannot make the child local.
	t.Run("temporary directory", func(t *testing.T) {
		tmp := filepath.Join(app, "tmp")
		if err := os.Mkdir(tmp, 0755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, child, "main.go", src+fmt.Sprintf("// %q\n", tmp))
		t.Run("cold", func(t *testing.T) {
			t.Setenv("TMPDIR", tmp)
			t.Setenv("TMP", tmp)
			t.Setenv("TEMP", tmp)
			check(t, childFile, "2")
		})
		check(t, childFile, "2")
	})

	// Both named-file invocations are called command-line-arguments. Force a
	// cold first build in each order while keeping the two inputs identical.
	checkOrders := func(t *testing.T, parentWant, childWant string) {
		for _, first := range []string{parentFile, childFile} {
			t.Run(first, func(t *testing.T) {
				body := src + fmt.Sprintf("// %q %s\n", app, t.Name())
				writeTestFile(t, app, "main.go", body)
				writeTestFile(t, child, "main.go", body)
				if first == parentFile {
					check(t, parentFile, parentWant)
					check(t, childFile, childWant)
				} else {
					check(t, childFile, childWant)
					check(t, parentFile, parentWant)
				}
			})
		}
	}
	t.Run("source only", func(t *testing.T) {
		checkOrders(t, "4", "2")
	})
}
