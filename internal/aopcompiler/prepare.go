package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hyperf/hf/internal/aopcomments"
)

const (
	internalTestBinding = "zz_hf_aop_bind_test.go"
	internalTestRuntime = "zz_hf_aop_rt_internal_test.go"
	externalTestRuntime = "zz_hf_aop_rt_test.go"
)

// prepare lets cmd/go select the active files (including platform constraints,
// cgo and test-only dependencies), collects cross-package Weave rules from
// local module packages, and injects runtime/binding virtual files into the
// shared overlay. No project source is rewritten.
func (o *Overlay) prepare(dir string, flags, patterns []string, mode overlayMode, env goEnv) error {
	tests := mode == buildTests
	// -coverpkg selects from the union of these dependencies. Its patterns
	// are not extra build roots, even when several test binaries are built.
	opts := []string{"-e", "-deps", "-json=Dir,Name,ImportPath,Module,DepOnly,Standard,ForTest,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,Imports,TestImports,XTestImports"}
	if tests {
		opts = append(opts, "-test")
	}
	data, err := goList(dir, flags, patterns, opts...)
	if err != nil {
		return err
	}
	pkgs, err := decodePackages(dir, flags, data)
	if err != nil {
		return err
	}

	pkgByPath := make(map[string]listedPackage, len(pkgs))
	// A promoted method can be declared by a transitive dependency.
	// Retain cmd/go's package metadata alongside the lazy export cache.
	scan := crossScan{dependencies: newDependencies(token.NewFileSet(), map[string]string{}, nil)}
	scan.dir, scan.flags = dir, flags
	scan.add(pkgs)
	pkgImports := make(map[string][]string, len(pkgs))
	scanned := make(map[string]bool)
	var crossDecls, testDecls []crossDecl
	for _, p := range pkgs {
		if p.Dir == "" || p.Name == "" {
			continue
		}
		basePath, _, _ := strings.Cut(p.ImportPath, " [")
		if p.ForTest != "" && (basePath == p.ForTest || basePath == p.ForTest+"_test") {
			continue
		}
		// The test driver is a synthetic main package stored in GOCACHE.
		if p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test") && len(p.GoFiles) == 1 && filepath.IsAbs(p.GoFiles[0]) {
			continue
		}
		if _, exists := pkgByPath[basePath]; !exists {
			// Declarations in internal tests share the target namespace.
			// Include them in shadow checks without scanning them as production files.
			target := p
			if tests && !p.DepOnly {
				target.GoFiles = slices.Concat(p.GoFiles, p.TestGoFiles)
			}
			pkgByPath[basePath] = target
		}
		for _, imp := range p.Imports {
			impBase, _, _ := strings.Cut(imp, " [")
			if !slices.Contains(pkgImports[basePath], impBase) {
				pkgImports[basePath] = append(pkgImports[basePath], impBase)
			}
		}

		if runtimePackage(basePath) {
			continue
		}
		named := p.ImportPath == "command-line-arguments"
		if named {
			// Explicit files can come from a nested module even though
			// cmd/go resolves their imports in the invoking module.
			p.local = o.Root != "" && OwnsDir(o.Root, p.Dir)
		}
		if !p.local {
			if named || p.Module != nil {
				o.nonlocal = append(o.nonlocal, basePath)
			}
			continue
		}
		scanGroup := func(declPkg, pkg, name string, files, allFiles []string) error {
			if len(files) == 0 {
				return nil
			}
			key := filepath.Join(p.Dir, name)
			if named {
				key = "named:" + key
			}
			if scanned[key] {
				return nil
			}
			scanned[key] = true
			needed, decls, err := o.scanFiles(&scan, p.Dir, declPkg, files, allFiles)
			if err != nil {
				return err
			}
			for _, d := range decls {
				// An external test sees symbols declared in export_test.go.
				// Keep bindings back into that package on its test variant.
				if d.targetPkg == scan.test {
					testDecls = append(testDecls, d)
				} else {
					crossDecls = append(crossDecls, d)
				}
			}
			if !needed {
				return nil
			}
			// A same-directory dependency may be listed before or after
			// the named files, depending on which file imports it.
			if named && slices.ContainsFunc(pkgs, func(dep listedPackage) bool {
				return dep.DepOnly && dep.Dir == p.Dir
			}) {
				name = "named_" + name
			}
			if err := o.runtimeFile(filepath.Join(p.Dir, name), pkg, named); err != nil {
				return err
			}
			// A Go command given explicit files ignores other directory
			// entries, even virtual ones. Keep the same spelling of the dir.
			if named {
				o.NamedFiles = append(o.NamedFiles, filepath.Join(filepath.Dir(patterns[0]), name))
			}
			return nil
		}
		prodFiles := slices.Concat(p.GoFiles, p.CgoFiles)
		if err := scanGroup(basePath, p.Name, virtualRuntime, prodFiles, prodFiles); err != nil {
			return err
		}
		if tests && !p.DepOnly {
			allTestFiles := slices.Concat(prodFiles, p.TestGoFiles)
			if err := scanGroup(basePath, p.Name, internalTestRuntime, p.TestGoFiles, allTestFiles); err != nil {
				return err
			}
			scan.test = basePath
			if err := scanGroup(basePath+"_test", p.Name+"_test", externalTestRuntime, p.XTestGoFiles, p.XTestGoFiles); err != nil {
				return err
			}
			scan.test = ""
		}
	}

	if len(crossDecls)+len(testDecls) == 0 {
		return nil
	}
	if mode != inspectSources && len(crossDecls) > 0 {
		crossDecls, err = entryBindings(pkgs, pkgImports, crossDecls, tests)
		if err != nil {
			return err
		}
	}
	bundles, err := synthesizeCrossBindings(crossDecls, pkgByPath, pkgImports)
	if err != nil {
		return err
	}
	if err := o.resolveCrossBundles(bundles, pkgByPath, env); err != nil || len(testDecls) == 0 {
		return err
	}
	testBundles, err := synthesizeCrossBindings(testDecls, pkgByPath, pkgImports)
	if err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(testBundles)) {
		p := pkgByPath[path]
		if err := o.addBinding(filepath.Join(p.Dir, internalTestBinding), testBundles[path]); err != nil {
			return err
		}
	}
	return nil
}

// cmd/go compiles a shared dependency with a single overlay. Each rule on it
// must be reachable from either every consuming binary or none of them.
// Bindings from an external test to its own package already live in that
// package's test variant and do not participate in this comparison.
func entryBindings(pkgs []listedPackage, imports map[string][]string, decls []crossDecl, tests bool) ([]crossDecl, error) {
	type consumers struct{ with, without string }
	use := make([]consumers, len(decls))
	for _, p := range pkgs {
		if p.DepOnly || p.ForTest != "" {
			continue
		}
		if tests {
			if len(p.TestGoFiles)+len(p.XTestGoFiles) == 0 {
				continue
			}
		} else if p.Name != "main" {
			continue
		}

		// Test-only imports extend this root, not every other package that
		// imports its production code. Include both internal and external tests.
		seen := make(map[string]bool)
		var visit func(string)
		visit = func(path string) {
			if seen[path] {
				return
			}
			seen[path] = true
			for _, dep := range imports[path] {
				visit(dep)
			}
		}
		visit(p.ImportPath)
		if tests {
			for _, dep := range slices.Concat(p.TestImports, p.XTestImports) {
				visit(dep)
			}
		}

		for i, d := range decls {
			active := seen[d.pkg.Path()]
			if strings.HasSuffix(d.file.path, "_test.go") {
				active = filepath.Dir(d.file.path) == p.Dir
			}
			if !seen[d.targetPkg] {
				if active {
					return nil, fmt.Errorf("%s: cross-package AOP target %q is not in the current build of %s", d.pos, d.targetPkg, p.ImportPath)
				}
				continue
			}
			c := &use[i]
			if active {
				c.with = p.ImportPath
			} else {
				c.without = p.ImportPath
			}
			if c.with != "" && c.without != "" {
				return nil, fmt.Errorf("%s: entries %s and %s share %s with different cross-package AOP bindings and must run separately", d.pos, c.with, c.without, d.targetPkg)
			}
		}
	}

	// A wildcard can also select a library whose declarations aren't linked
	// into any consumer of this target. Keep standalone library validation.
	selected := decls[:0]
	for i, d := range decls {
		if use[i].without == "" {
			selected = append(selected, d)
		}
	}
	return selected, nil
}

// DependencyPaths returns exceptions to the proxy's import-path scope.
// Resolve ownership before cmd/go stages overlay, coverage or cgo inputs.
func (o *Overlay) DependencyPaths(module string) []string {
	var paths []string
	for _, path := range o.nonlocal {
		if path == "command-line-arguments" || strings.HasPrefix(path, module+"/") {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (o *Overlay) runtimeFile(path, pkg string, named bool) error {
	var data []byte
	if named {
		// Explicit files ignore tags. Do not let a script's import enter
		// the ordinary package that the script imports from this directory.
		data = []byte("//go:build ignore\n\n")
	}
	data = fmt.Appendf(data, "package %s\nimport _ %q\n", pkg, RuntimePath)
	return o.addSource(path, data)
}

// scanFiles checks whether any file in names requires the local AOP runtime
// and collects cross-package Weave rules declared in those files.
func (o *Overlay) scanFiles(scan *crossScan, dir, declPkg string, names, all []string) (bool, []crossDecl, error) {
	var needRT bool
	u := unit{fset: token.NewFileSet(), deps: scan.dependencies}
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return false, nil, err
		}
		if !marked(data) {
			continue
		}

		file := source{path: path, data: data}
		if err := file.parse(u.fset); err != nil {
			return false, nil, err
		}
		ignored, err := aopcomments.Filter(file.syntax)
		if err != nil {
			return false, nil, fmt.Errorf("%s: %w", path, err)
		}
		if o.hasAnnotationDirective(file.syntax, ignored) {
			needRT = true
		}
		if importsAOP(file.syntax) {
			o.UsesAOP = true
			u.files = append(u.files, &file)
		}
	}
	// Weave, OnAnnotation and synthesized bindings already import aop.
	// Only annotation comments can require a missing dependency.
	decls, err := scan.collect(&u, declPkg, dir, all)
	return needRT && len(u.files) == 0, decls, err
}

func (o *Overlay) hasAnnotationDirective(f *ast.File, ignored map[*ast.Comment]bool) bool {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if ignored[c] {
				continue
			}
			kind, _ := aopcomments.Split(c.Text)
			switch kind {
			case "annotation":
				o.UsesAOP = true
				return true
			case "before", "aspect", "after", "repeat":
				o.UsesAOP = true
			}
		}
	}
	return false
}

func importsAOP(f *ast.File) bool {
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == RuntimePath {
			return true
		}
	}
	return false
}
