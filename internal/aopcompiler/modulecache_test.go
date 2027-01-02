package aopcompiler

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/mod/sumdb/dirhash"
)

func TestOverlayModuleCache(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, root)
	}
	modCache := filepath.Join(root, "modcache")
	const replacement = "example.org/fork@v1.2.3"
	src := filepath.Join(modCache, replacement)
	writeOverlayFile(t, filepath.Join(src, "go.mod"), "module example.org/lib\n")
	writeOverlayFile(t, filepath.Join(src, "lib.go"), "package lib\n")
	writeOverlayFile(t, filepath.Join(src, "assets", "value"), "original")
	sum, err := dirhash.HashDir(src, replacement, dirhash.DefaultHash)
	if err != nil {
		t.Fatal(err)
	}

	m := overlayModule{
		Path: "example.org/lib", Version: "v1.0.0", Dir: src,
		Replace: &overlayModule{Path: "example.org/fork", Version: "v1.2.3", Dir: src, Sum: sum},
	}
	copyModule := func() string {
		dst, err := m.materialize(modCache, filepath.Join(t.TempDir(), "private"))
		if err != nil {
			t.Error(err)
		}
		return dst
	}

	var paths [4]string
	var wg sync.WaitGroup
	for i := range paths {
		wg.Go(func() { paths[i] = copyModule() })
	}
	wg.Wait()
	copied := paths[0]
	for _, path := range paths {
		if path == "" || path == src || path != copied {
			t.Fatalf("concurrent overlays did not share a private copy: %v", paths)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(copied)); err != nil || len(entries) != 1 {
		t.Fatalf("concurrent publication left staging files: %v, %v", entries, err)
	}
	asset := filepath.Join(copied, "assets", "value")
	info, err := os.Stat(asset)
	if err != nil || info.Mode().Perm()&0222 != 0 {
		t.Fatalf("expected read-only embedded asset, got %v, %v", info, err)
	}
	if m.Replace.cachedDir(root) != "" {
		t.Fatal("accepted a destination inside GOMODCACHE")
	}
	for _, name := range []string{"cache root", "ancestor of missing cache root"} {
		t.Run(name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "alias", "home")
			for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
				t.Setenv(key, home)
			}
			link, err := os.UserCacheDir()
			if err != nil {
				t.Fatal(err)
			}
			if name != "cache root" {
				link = filepath.Dir(home)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(modCache, link); err != nil {
				t.Skip(err)
			}
			if got := m.Replace.cachedDir(modCache); got != "" {
				t.Errorf("cache redirected into GOMODCACHE: %s", got)
			}
			if entries, err := os.ReadDir(modCache); err != nil || len(entries) != 1 {
				t.Fatalf("changed GOMODCACHE: %v, %v", entries, err)
			}
		})
	}
	m.Replace.Sum = ""
	if dst := copyModule(); dst == copied || dst == src {
		t.Fatal("reused a module without a checksum")
	}
	m.Replace.Sum = sum

	// A valid-looking path is insufficient. Revalidate bytes and reject symlinks.
	if err := os.Chmod(asset, 0600); err != nil {
		t.Fatal(err)
	}
	writeOverlayFile(t, asset, "tampered")
	if err := os.Chmod(asset, 0400); err != nil {
		t.Fatal(err)
	}
	fresh := copyModule()
	if v, err := os.ReadFile(filepath.Join(fresh, "assets", "value")); fresh == copied || err != nil || string(v) != "original" {
		t.Fatalf("invalid cache reused: %s %q %v", fresh, v, err)
	}
	if err := os.Remove(asset); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, "assets", "value"), asset); err == nil && copyModule() == copied {
		t.Fatal("accepted symlink to matching contents")
	}
	if v, err := os.ReadFile(filepath.Join(src, "assets", "value")); err != nil || string(v) != "original" {
		t.Fatal("mutated module cache")
	}
}
