package aopcompiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidationListenerShadowedError(t *testing.T) {
	dir := t.TempDir()
	testModule(t, dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	writeOverlayFile(t, filepath.Join(dir, "adv/adv.go"), `package adv
import ("context"; a "github.com/hyperf/hf/aop")
func Trace(_ context.Context, p a.Point) error { return p.Proceed() }
`)
	writeOverlayFile(t, filepath.Join(dir, "listener/listener.go"), `package listener
import ("sample/adv"; a "github.com/hyperf/hf/aop")
var error = "shadow"
type Tag struct{}
var _ = a.OnAnnotation[Tag](a.Func(adv.Trace))
`)
	if _, err := inspectPlans(dir, nil, "./listener"); err == nil || !strings.Contains(err.Error(), "predeclared") {
		t.Fatalf("want predeclared error diagnostic, got %v", err)
	}
}

func TestMayExportPointGenericAlias(t *testing.T) {
	src := []byte(`package helper
import "example.org/aliaspkg"
func Log(p aliaspkg.P[int]) { _ = p.Meta() }
`)
	if !mayExportPoint(src) {
		t.Fatal("mayExportPoint missed generic type alias parameter")
	}
}

func TestBindingRootsSymlinkDedupAndOwnsDirectory(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	linkDir := filepath.Join(base, "link")
	if err := os.MkdirAll(filepath.Join(realDir, "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	writeOverlayFile(t, filepath.Join(realDir, "go.mod"), "module example.org/app\ngo 1.26.0\n")
	writeOverlayFile(t, filepath.Join(realDir, "go.work"), "go 1.26.0\nuse .\n")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skip(err)
	}

	env := goEnv{
		GOMOD:  filepath.Join(linkDir, "go.mod"),
		GOWORK: filepath.Join(realDir, "go.work"),
	}
	if roots := env.bindingRoots(); len(roots) != 1 {
		t.Fatalf("expected symlinked GOMOD/GOWORK to deduplicate, got %v", roots)
	}

	local, err := ownsDirectory(realDir, filepath.Join(linkDir, "pkg"))
	if err != nil || !local {
		t.Fatalf("ownsDirectory through symlink = (%t, %v), want (true, nil)", local, err)
	}
	subLink := filepath.Join(base, "sublink")
	if err := os.Symlink(filepath.Join(realDir, "pkg"), subLink); err != nil {
		t.Skip(err)
	}
	if local, err := ownsDirectory(realDir, subLink); err != nil || !local {
		t.Fatalf("ownsDirectory through direct subdir symlink = (%t, %v), want (true, nil)", local, err)
	}
}

func TestHasForeignVirtualGoMod(t *testing.T) {
	root := t.TempDir()
	writeOverlayFile(t, filepath.Join(root, "go.mod"), "module example.org/app\ngo 1.26.0\n")
	modDir := filepath.Join(root, "tmp", "overlay", "mod0")
	pkgDir := filepath.Join(modDir, "sub")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	overlay := map[string]string{
		filepath.Join(modDir, "go.mod"): filepath.Join(root, "tmp", "synthetic.mod"),
	}
	if !hasForeignVirtualGoMod(root, pkgDir, overlay) {
		t.Fatal("expected virtual go.mod inside TMPDIR to mark foreign module")
	}
	if hasForeignVirtualGoMod(root, root, overlay) {
		t.Fatal("root itself must not be marked foreign")
	}
}
