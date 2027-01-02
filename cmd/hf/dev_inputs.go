package main

import (
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func devSource(name string) bool {
	switch name {
	case "zz_hyperf.gen.go", "zz_hyperf_weave.gen.go":
		return false
	case "go.mod", "go.sum":
		return true
	}
	switch filepath.Ext(name) {
	case ".go", ".tmpl", ".tpl", ".html", ".lua":
		return true
	}
	return false
}

// Poll contents instead of timestamps so atomic saves, removals and same-size
// edits have the same semantics. Scan only the selected profile tree for JSON.
func devInputs(root string) (map[string][32]byte, error) {
	out := map[string][32]byte{}
	dirs, err := projectRuntimeDirs(root)
	if err != nil {
		return nil, err
	}
	profile, err := runtimeTarget(dirs.profile)
	if err != nil {
		return nil, err
	}
	for index, base := range []string{root, profile} {
		profiles := index == 1
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) && (profiles || path != base) {
					return nil
				}
				return err
			}
			if path == base {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				switch name {
				case "dist", "tmp", "temp", "node_modules", "vendor":
					return fs.SkipDir
				case "archive", "wired":
					if filepath.Dir(path) == root {
						return fs.SkipDir
					}
				}
				if strings.HasPrefix(name, ".") {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || strings.HasPrefix(name, ".") {
				return nil
			}
			if profiles && filepath.Ext(name) != ".json" || !profiles && !devSource(name) {
				return nil
			}
			file, err := os.Open(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			defer file.Close()
			h := sha256.New()
			if _, err = io.Copy(h, file); err != nil {
				return err
			}
			out[path] = [32]byte(h.Sum(nil))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// appRoot can select src/modules in a module rooted one level up.
	// Watch only that module's dependency files, never its entire tree.
	if _, own := out[filepath.Join(root, "go.mod")]; !own && filepath.Base(root) == "src" {
		for _, name := range []string{"go.mod", "go.sum"} {
			path := filepath.Join(filepath.Dir(root), name)
			dep, err := readDependency(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if dep.exists {
				out[path] = sha256.Sum256(dep.data)
			}
		}
	}
	return out, nil
}
