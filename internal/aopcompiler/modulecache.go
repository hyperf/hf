package aopcompiler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/mod/sumdb/dirhash"
)

type overlayModule struct {
	Path, Dir, Version, Sum, GoMod string
	Main                           bool
	Replace                        *overlayModule
}

func (m *overlayModule) source() *overlayModule {
	if m.Replace != nil {
		return m.Replace
	}
	return m
}

// A stable source directory lets Go reuse its own build cache. Share only
// verified module contents. Bindings and module replacements stay per build.
func (m *overlayModule) materialize(modCache, private string) (string, error) {
	m = m.source()
	if m.Version != "" && m.Sum != "" {
		if dir := m.cachedDir(modCache); dir != "" {
			return dir, nil
		}
	}
	return private, os.CopyFS(private, os.DirFS(m.Dir))
}

// Resolve existing parents before creating anything. A missing cache directory
// may still have a parent that points into GOMODCACHE.
func userCacheRoot() string {
	root, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(root) {
		return ""
	}
	var suffix string
	for {
		dir, err := filepath.EvalSymlinks(root)
		if err == nil {
			return filepath.Join(dir, suffix)
		}
		parent := filepath.Dir(root)
		if !errors.Is(err, fs.ErrNotExist) || parent == root {
			return ""
		}
		suffix = filepath.Join(filepath.Base(root), suffix)
		root = parent
	}
}

// Leave an invalid cache entry alone. Another build may still be using it.
func (m *overlayModule) cachedDir(modCache string) string {
	root := userCacheRoot()
	modCache, err := filepath.EvalSymlinks(modCache)
	if err != nil || root == "" {
		return ""
	}
	// Do not let a cache entry redirect writes into the module cache.
	for _, part := range []string{"hf", "aop", "v1"} {
		root = filepath.Join(root, part)
		if info, err := os.Lstat(root); err == nil && !info.IsDir() {
			return ""
		}
	}
	if rel, err := filepath.Rel(modCache, root); err == nil && filepath.IsLocal(rel) {
		return ""
	}

	id := m.Path + "@" + m.Version
	key := sha256.Sum256([]byte(id + "\n" + m.Sum))
	dst := filepath.Join(root, fmt.Sprintf("%x", key))
	if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(root, 0700); err != nil {
			return ""
		}
		stage, err := os.MkdirTemp(root, ".copy-")
		if err != nil {
			return ""
		}
		defer os.RemoveAll(stage)
		if err := os.CopyFS(stage, os.DirFS(m.Dir)); err != nil || !m.verify(stage, true) {
			return ""
		}
		if os.Rename(stage, dst) == nil {
			return dst
		}
		// Another invocation may have published the same module first.
	}
	if m.verify(dst, false) {
		return dst
	}
	return ""
}

// Check the actual files against go list's checksum on every reuse. A cached
// symlink could expose files outside the tree even if its contents match.
func (m *overlayModule) verify(dir string, freeze bool) bool {
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fs.ErrInvalid
		}
		if freeze {
			return os.Chmod(path, 0444)
		}
		return nil
	})
	if err != nil {
		return false
	}
	sum, err := dirhash.HashDir(dir, m.Path+"@"+m.Version, dirhash.DefaultHash)
	return err == nil && sum == m.Sum
}
