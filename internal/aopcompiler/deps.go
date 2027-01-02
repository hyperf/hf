package aopcompiler

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Keep binary imports shared between the target and the source of each
// imported advice. Export data alone does not contain the Point accesses.
type dependencies struct {
	types.Importer
	archives map[string]string
	listed   map[string]*listedPackage
	source   map[string]*unit
	helpers  map[string]*unit
	flags    []string
	dir      string
}

func newDependencies(fset *token.FileSet, archives, aliases map[string]string) *dependencies {
	return &dependencies{
		Importer: archiveImporter(fset, archives, aliases),
		archives: archives,
		listed:   make(map[string]*listedPackage),
		source:   make(map[string]*unit),
		helpers:  make(map[string]*unit),
	}
}

func (d *dependencies) Import(path string) (*types.Package, error) {
	if u := d.source[path]; u != nil {
		return u.pkg, nil
	}
	return d.Importer.Import(path)
}

func (d *dependencies) add(pkgs []listedPackage) {
	for i := range pkgs {
		p := &pkgs[i]
		d.listed[p.ImportPath] = p
	}
	for _, p := range d.listed {
		if p.Export != "" && d.archives[p.ImportPath] == "" {
			d.archives[p.ImportPath] = p.Export
		}
	}
}

// An external test imports the package built with its internal tests.
// Only ask for that test graph; -test on every import would introduce
// unrelated variants. Later entries replace their production equivalents.
func listImports(dir string, flags []string, paths ...string) ([]listedPackage, error) {
	_, suffix, _ := strings.Cut(os.Getenv("TOOLEXEC_IMPORTPATH"), " [")
	test, ok := strings.CutSuffix(suffix, ".test]")
	if !ok || test == "command-line-arguments" {
		return listPackages(dir, flags, paths...)
	}
	pkgs, err := listPackages(dir, append(slices.Clone(flags), "-test"), test)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(pkgs))
	for i := range pkgs {
		p := &pkgs[i]
		p.ImportPath, _, _ = strings.Cut(p.ImportPath, " [")
		seen[p.ImportPath] = true
		for j, path := range p.Imports {
			p.Imports[j], _, _ = strings.Cut(path, " [")
		}
	}
	// -coverpkg compiles packages outside test's own import graph with the
	// same [test.test] suffix; fetch any missing requested paths separately.
	var missing []string
	for _, path := range paths {
		if !seen[path] {
			missing = append(missing, path)
		}
	}
	if len(missing) == 0 {
		return pkgs, nil
	}
	extra, err := listPackages(dir, flags, missing...)
	if err != nil {
		return nil, err
	}
	return append(extra, pkgs...), nil
}

// helperUnit caches source analysis separately from the caller's advice graph.
// Resolving a helper's own imports may rebuild source, so it cannot share that
// map with the caller. An advice unit already has its listeners expanded.
func (u *unit) helperUnit(path string) (*unit, error) {
	d := u.deps
	source := d.source[path]
	if source != nil && source.advice != nil {
		return source, nil
	}
	if owner := d.helpers[path]; owner != nil {
		return owner, nil
	}
	deps := *d
	deps.source = make(map[string]*unit)
	var owner unit
	if source != nil {
		// A package between an aspect and its consumer is already type-checked.
		owner = *source
		owner.deps = &deps
	} else {
		if d.listed[path] == nil {
			pkgs, err := listImports(d.dir, d.flags, path)
			if err != nil {
				return nil, err
			}
			d.add(pkgs)
		}
		pkg := d.listed[path]
		if pkg == nil {
			return nil, fmt.Errorf("no source for %s", path)
		}
		files, err := pkg.sources()
		if err != nil {
			return nil, err
		}
		owner = unit{fset: u.fset, files: files, dependency: !pkg.local, binding: pkg.bindingFile()}
		if err := owner.check(path, &deps); err != nil {
			return nil, err
		}
	}
	if _, err := owner.resolveTargets(); err != nil {
		return nil, err
	}
	d.helpers[path] = &owner
	return &owner, nil
}

func (u *unit) loadAdvice(targets []*target) error {
	advice := make(map[string]bool)
	add := func(hooks []hook) {
		for _, h := range hooks {
			if h.fn.Pkg() != u.pkg {
				advice[h.fn.Pkg().Path()] = true
			}
		}
	}
	annotated := false
	for _, t := range targets {
		for _, v := range t.variants() {
			add(v.hooks)
			annotated = annotated || len(v.annotations) > 0
		}
	}
	for _, l := range u.listeners {
		add(l.hooks)
	}
	if len(advice) == 0 && !annotated {
		return nil
	}
	d := u.deps
	var missing []string
	for _, pkg := range u.pkg.Imports() {
		if d.listed[pkg.Path()] == nil && advicePackage(pkg.Path()) {
			missing = append(missing, pkg.Path())
		}
	}
	if len(missing) > 0 {
		pkgs, err := listImports(d.dir, d.flags, missing...)
		if err != nil {
			return err
		}
		d.add(pkgs)
	}
	if annotated {
		if err := u.findListeners(advice); err != nil {
			return err
		}
	}
	// A listener can forward to an implementation in a third package.
	// Recheck importers only when a new source package is discovered.
	for len(advice) > 0 {
		count := len(advice)
		clear(d.source)
		if err := u.loadSources(advice); err != nil {
			return err
		}
		for _, pkg := range u.pkg.Imports() {
			if owner := d.source[pkg.Path()]; owner != nil {
				for _, l := range owner.listeners {
					add(l.hooks)
				}
			}
		}
		if len(advice) == count {
			break
		}
	}
	return nil
}

func advicePackage(path string) bool {
	return path != "unsafe" && path != "C" && path != "context" && !runtimePackage(path)
}

// Only a direct import of aop can declare a listener. The name check is
// a prefilter; collect resolves the actual Go symbol.
func (u *unit) findListeners(advice map[string]bool) error {
	for _, pkg := range u.pkg.Imports() {
		p := u.deps.listed[pkg.Path()]
		if p == nil || advice[p.ImportPath] || !slices.Contains(p.Imports, RuntimePath) || !advicePackage(p.ImportPath) {
			continue
		}
		files, err := p.sources()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(files, func(f *source) bool { return bytes.Contains(f.data, []byte("OnAnnotation")) }) {
			advice[p.ImportPath] = true
		}
	}
	return nil
}

func (u *unit) loadSources(advice map[string]bool) error {
	d := u.deps
	// A named type must have one identity in the entire import graph. If
	// package B exposes a type from advice package A, check B from source
	// against that same A, even when B itself supplies no advice.
	visited := map[string]bool{}
	var visit func(string) error
	visit = func(path string) error {
		if visited[path] || !advicePackage(path) {
			return nil
		}
		visited[path] = true
		p := d.listed[path]
		if p == nil {
			return fmt.Errorf("missing package information for %s", path)
		}
		needed := advice[path]
		for _, dep := range p.Imports {
			if err := visit(dep); err != nil {
				return err
			}
			if d.source[dep] != nil {
				needed = true
			}
		}
		if !needed {
			return nil
		}
		files, err := p.sources()
		if err != nil {
			return err
		}
		owner := &unit{fset: u.fset, files: files, dependency: !p.local, binding: p.bindingFile()}
		if err := owner.check(path, d); err != nil {
			return err
		}
		if advice[path] {
			decls, err := owner.collect()
			if err != nil {
				return err
			}
			// An imported function can itself be woven by a listener visible
			// only in its own package. Such a function cannot be advice.
			if slices.ContainsFunc(decls, func(t *target) bool { return len(t.annotations) != 0 || len(t.instances) != 0 }) {
				count := len(advice)
				if err := owner.findListeners(advice); err != nil {
					return err
				}
				if len(advice) == count {
					if err := owner.expandTargets(decls); err != nil {
						return err
					}
				}
			}
		}
		d.source[path] = owner
		return nil
	}
	for _, pkg := range u.pkg.Imports() {
		if err := visit(pkg.Path()); err != nil {
			return err
		}
	}
	return nil
}

func (u *unit) publicImports(path string, flags []string) error {
	var imports []string
	for _, f := range u.files {
		for _, spec := range f.syntax.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if name != "unsafe" && name != "C" && !slices.Contains(imports, name) {
				imports = append(imports, name)
			}
		}
	}
	if len(imports) == 0 {
		return fmt.Errorf("no public imports for %s", path)
	}
	pkgs, err := listImports("", flags, imports...)
	if err != nil {
		return err
	}
	d := newDependencies(u.fset, map[string]string{}, nil)
	d.flags = flags
	d.add(pkgs)
	u.deps = d
	return u.typecheck(path)
}
