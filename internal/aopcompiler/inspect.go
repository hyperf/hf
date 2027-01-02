package aopcompiler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

type listedPackage struct {
	overlay                                     map[string]string
	original                                    string
	bound, local                                bool
	Dir, Name, ImportPath, Export, ForTest      string
	GoFiles, CgoFiles, CompiledGoFiles, Imports []string
	TestGoFiles, XTestGoFiles                   []string
	TestImports, XTestImports                   []string
	DepOnly, Standard                           bool
	Module                                      *overlayModule
}

// IsGoFile follows cmd/go's distinction between source files and package
// paths ending in .go, such as github.com/nats-io/nats.go.
func IsGoFile(dir, path string) bool {
	if !strings.HasSuffix(path, ".go") {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Query the active build, respecting file suffixes, build constraints and
// module replacements. Dependency archives are read, never executed.
func listPackages(dir string, flags []string, patterns ...string) ([]listedPackage, error) {
	for _, pattern := range patterns {
		if pattern == "" || strings.HasPrefix(pattern, "-") || IsGoFile(dir, pattern) {
			return nil, fmt.Errorf("expected a Go package pattern, got %q", pattern)
		}
	}
	out, err := goList(dir, flags, patterns, "-deps", "-compiled", "-export",
		"-json=Dir,ImportPath,Export,GoFiles,CgoFiles,CompiledGoFiles,Imports,DepOnly,Standard,Module,Name,ForTest,TestGoFiles")
	if err != nil {
		return nil, err
	}
	return decodePackages(dir, flags, out)
}

func decodePackages(dir string, flags []string, out []byte) ([]listedPackage, error) {
	overlay, err := OverlayFiles(flags)
	if err != nil {
		return nil, err
	}
	local := make(map[string]bool)
	var packages []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p listedPackage
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		// All workspace modules are Main. The proxy only weaves the
		// invoking module and the packages selected by external bindings.
		if p.Module != nil && p.Module.Main {
			root := p.Module.Dir
			if _, ok := local[root]; !ok {
				local[root], err = ownsDirectory(root, dir)
				if err != nil {
					return nil, err
				}
			}
			p.local = local[root]
		}
		p.overlay = overlay
		p.bound = overlay[filepath.Join(p.Dir, virtualBinding)] != "" &&
			(slices.Contains(p.GoFiles, virtualBinding) || slices.Contains(p.CgoFiles, virtualBinding))
		packages = append(packages, p)
	}
	return packages, nil
}

func (p listedPackage) sources() ([]*source, error) {
	var files []*source
	for i, path := range p.CompiledGoFiles {
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.Dir, path)
		}
		filename := path
		if backing := p.overlay[path]; backing != "" {
			filename, path = backing, backing
		} else if p.original != "" && filepath.Dir(path) == p.Dir {
			path = filepath.Join(p.original, filepath.Base(path))
		}
		data, err := os.ReadFile(filename)
		if err != nil {
			return nil, err
		}
		files = append(files, &source{path: path, data: data, index: i})
	}
	return files, nil
}

func (p *listedPackage) bindingFile() string {
	if !p.bound {
		return ""
	}
	return p.overlay[filepath.Join(p.Dir, virtualBinding)]
}

type plan struct {
	*unit
	targets []target
}

func inspectPlans(dir string, flags []string, patterns ...string) ([]plan, error) {
	return inspectPlansFrom(dir, flags, "", patterns, false)
}

// Discover declarations separately from the packages displayed or edited.
// An explicit -from restricts discovery even for a module-wide query.
func diagnosticOverlay(dir string, flags []string, from string, patterns []string) (*Overlay, error) {
	if from != "" {
		return NewOverlay(dir, flags, from)
	}
	if !slices.Contains(patterns, "./...") {
		patterns = append([]string{"./..."}, patterns...)
	}
	return NewOverlay(dir, flags, patterns...)
}

func (o *Overlay) packages(dir string, flags, patterns []string) ([]listedPackage, error) {
	pkgs, err := listPackages(dir, flags, patterns...)
	if err != nil {
		return nil, err
	}
	for i := range pkgs {
		pkgs[i].original = o.original[pkgs[i].ImportPath]
	}
	return pkgs, nil
}

func inspectPlansFrom(dir string, flags []string, from string, patterns []string, includeBoundDeps bool) ([]plan, error) {
	o, err := diagnosticOverlay(dir, flags, from, patterns)
	if err != nil {
		return nil, err
	}
	defer o.Close()
	flags, err = o.Flags(flags)
	if err != nil {
		return nil, err
	}
	pkgs, err := o.packages(dir, flags, patterns)
	if err != nil {
		return nil, err
	}
	// Include bound dependencies of this selection only. In particular, a
	// strict check on one package must not pull in unrelated targets.
	if includeBoundDeps || slices.Contains(patterns, "./...") {
		for i := range pkgs {
			if pkgs[i].bound || (includeBoundDeps && from != "" && pkgs[i].local) {
				pkgs[i].DepOnly = false
			}
		}
	}
	return plansFor(dir, flags, pkgs)
}

func plansFor(dir string, flags []string, pkgs []listedPackage) ([]plan, error) {
	return selectedPlans(dir, flags, pkgs, func(p listedPackage) bool {
		// Keep explicit workspace inspections and cross-package bound targets.
		// A dependency of the selected package is woven only when owned by the launching module.
		return ((p.Module != nil && p.Module.Main && (!p.DepOnly || OwnsDir(p.Module.Dir, dir))) || p.bound) && !runtimePackage(p.ImportPath)
	})
}

func selectedPlans(dir string, flags []string, pkgs []listedPackage, selected func(listedPackage) bool) ([]plan, error) {
	index := newDependencies(token.NewFileSet(), make(map[string]string), nil)
	index.add(pkgs)
	var plans []plan
	for _, pkg := range pkgs {
		if !selected(pkg) {
			continue
		}
		files, err := pkg.sources()
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(files, func(f *source) bool {
			return marked(f.data)
		}) {
			continue
		}
		// ComponentBindings inspects the component's own rules without an
		// overlay for diagnostics. An overlaid dependency must instead use
		// the same source boundary as CompileExternal.
		u := &unit{files: files, fset: token.NewFileSet(), dependency: pkg.bound && !pkg.local, binding: pkg.bindingFile()}
		deps := newDependencies(u.fset, index.archives, nil)
		deps.listed = index.listed
		deps.dir = dir
		deps.flags = flags
		if err := u.check(pkg.ImportPath, deps); err != nil {
			return nil, err
		}
		targets, err := u.plan()
		if err != nil {
			return nil, err
		}
		if !pkg.DepOnly && (len(targets) > 0 || len(u.crossWeaves) > 0) {
			plans = append(plans, plan{unit: u, targets: targets})
		}
	}
	return plans, nil
}

// Check validates the exact overlay and flags selected for the build.
func (o *Overlay) Check(dir string, flags []string, pattern string) error {
	pkgs, err := o.packages(dir, flags, append([]string{pattern}, o.Targets()...))
	if err != nil {
		return err
	}
	_, err = plansFor(dir, flags, pkgs)
	return err
}

// Binding describes one resolved advice at its binding site. Required refers
// only to this declaration, even when another binding in the package uses Require.
type Binding struct {
	Package, Target, Advice, Kind, Source, File string
	Line, Priority                              int
	Required                                    bool
}

// Use physical locations for ordinary Go files, ignoring user //line markers.
// Synthesized cross-package bindings carry //line markers back to the user's
// declaring Go source, and cmd/cgo stages generated files in GOCACHE.
func (p plan) bindingPosition(at token.Pos) (token.Position, error) {
	pkg := p.deps.listed[p.pkg.Path()]
	raw := p.fset.PositionFor(at, false)
	if p.binding != "" && raw.Filename == p.binding {
		if adj := p.fset.PositionFor(at, true); adj.IsValid() && adj.Filename != "" {
			return adj, nil
		}
		return raw, nil
	}
	if filepath.Dir(raw.Filename) == pkg.Dir && slices.Contains(pkg.GoFiles, filepath.Base(raw.Filename)) {
		return raw, nil
	}
	adj := p.fset.PositionFor(at, true)
	if filepath.Dir(adj.Filename) == pkg.Dir && slices.Contains(pkg.CgoFiles, filepath.Base(adj.Filename)) {
		for _, f := range p.files {
			if f.path == raw.Filename && ast.IsGenerated(f.syntax) && p.fset.Position(f.syntax.Package).Filename == adj.Filename {
				return adj, nil
			}
		}
	}
	return token.Position{}, fmt.Errorf("cannot map AOP binding in %s to an active source file", pkg.ImportPath)
}

// Bindings reports the validated advice chain of each target in entry order.
// Plain metadata tags have no advice. This does not inspect a compiled binary.
func Bindings(dir string, flags []string, patterns ...string) ([]Binding, error) {
	return BindingsFrom(dir, flags, "", patterns...)
}

// BindingsFrom limits discovery to an executable's graph when entry is set.
func BindingsFrom(dir string, flags []string, entry string, patterns ...string) ([]Binding, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	plans, err := inspectPlansFrom(dir, flags, entry, patterns, true)
	if err != nil {
		return nil, err
	}
	return bindings(plans)
}

// ComponentBinding keeps ownership separate from the selected target. A
// dependency can declare rules for another package, even without local hooks.
type ComponentBinding struct {
	Component, Target, Advice string
	Required                  bool
}

// ComponentBindings resolves the named components as targets for diagnostics.
// Dependencies still supply types and advice without becoming targets themselves.
func ComponentBindings(dir string, names []string) ([]ComponentBinding, error) {
	if len(names) == 0 {
		return nil, nil
	}
	pkgs, err := listPackages(dir, nil, names...)
	if err != nil {
		return nil, err
	}
	plans, err := selectedPlans(dir, nil, pkgs, func(p listedPackage) bool { return !p.DepOnly && !runtimePackage(p.ImportPath) })
	if err != nil {
		return nil, err
	}
	local, err := bindings(plans)
	if err != nil {
		return nil, err
	}
	var rows []ComponentBinding
	for _, h := range local {
		rows = append(rows, ComponentBinding{h.Package, h.Package + "." + h.Target, h.Advice, h.Required})
	}
	// No overlay is applied to independent components. Report their own
	// cross-package declarations in source order, without activating them.
	for _, p := range plans {
		calls := slices.SortedFunc(maps.Keys(p.crossWeaves), func(a, b *ast.CallExpr) int {
			return int(a.Pos() - b.Pos())
		})
		for _, call := range calls {
			pos, err := p.bindingPosition(call.Pos())
			if err != nil {
				return nil, err
			}
			arg := call.Args[0]
			path, err := p.crossTarget(arg)
			if err != nil {
				return nil, err
			}
			target := path + " via " + types.ExprString(arg)
			if fn, ok := p.info.Uses[callee(arg)].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == path {
				name := fn.Name()
				if recv := fn.Signature().Recv(); recv != nil {
					name = receiverName(recv) + "." + name
				}
				target = path + "." + name
			}
			rows = append(rows, ComponentBinding{
				Component: p.pkg.Path(), Target: target,
				Advice:   fmt.Sprintf("cross-package Weave at %s:%d", filepath.Base(pos.Filename), pos.Line),
				Required: len(p.required[p.crossWeaves[call]]) > 0,
			})
		}
	}
	return rows, nil
}

func bindings(plans []plan) ([]Binding, error) {
	var rows []Binding
	for _, p := range plans {
		for i := range p.targets {
			for _, v := range p.targets[i].variants() {
				for _, h := range v.hooks {
					pos, err := p.bindingPosition(h.pos)
					if err != nil {
						return nil, err
					}
					b := Binding{
						Package: p.pkg.Path(), Target: p.targetName(v), Advice: h.name, Kind: "around",
						File: pos.Filename, Line: pos.Line, Priority: h.priority,
					}
					switch {
					case h.ann != nil && h.ann.directive:
						b.Source = "directive"
					case h.ann != nil:
						b.Source, b.Required = "annotation", h.ann.required
					case h.spec != nil:
						b.Source, b.Required = "weave", len(p.required[h.spec]) > 0
					default:
						b.Source = "directive"
					}
					rows = append(rows, b)
				}
			}
		}
	}
	return rows, nil
}

func (t target) name() string {
	name := t.decl.Name.Name
	if recv := t.sig.Recv(); recv != nil {
		name = receiverName(recv) + "." + name
	}
	return name
}

func (t target) matches(query string) bool {
	if query == t.name() {
		return true
	}
	// Retain queries using an alias from a pre-existing method declaration.
	if recv := t.sig.Recv(); recv != nil {
		spelling := types.TypeString(recv.Type(), func(*types.Package) string { return "" })
		return query == strings.TrimPrefix(spelling, "*")+"."+t.decl.Name.Name
	}
	return false
}

func location(p token.Position) string {
	name := p.Filename
	if cwd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(cwd, name); err == nil {
			name = rel
		}
	}
	return fmt.Sprintf("%s:%d", filepath.ToSlash(name), p.Line)
}

func (u *unit) at(pos token.Pos) string { return location(u.fset.Position(pos)) }

// A promoted Process belongs to its embedded receiver. Reverse lookups
// identify the registered type, while DEFINED still points at Process.
func (u *unit) aspectIdentity(h hook) (*types.Package, string) {
	if h.value == nil {
		return h.fn.Pkg(), h.fn.Name()
	}
	if h.ann != nil && h.ann.registration.pkg != u.pkg {
		u = u.deps.source[h.ann.registration.pkg.Path()]
	}
	typ := types.Unalias(u.info.TypeOf(h.value.expr))
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = types.Unalias(ptr.Elem())
	}
	if n, ok := typ.(*types.Named); ok {
		return n.Obj().Pkg(), n.Obj().Name()
	}
	return u.pkg, h.name // Anonymous struct embedding an aspect.
}

func (u *unit) definition(h hook) string {
	return u.at(h.fn.Pos())
}

func (u *unit) annotationSource(a *annotation) string {
	if l := a.registration; l != nil {
		return fmt.Sprintf("%s  OnAnnotation %s at %s", a.detail(), l.pkg.Path(), u.at(l.pos))
	}
	return a.detail() + "  metadata only"
}

func (u *unit) explain(t target) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s.%s  %s\n\n", u.pkg.Path(), u.targetName(&t), u.at(t.decl.Pos()))
	for _, a := range t.annotations {
		fmt.Fprintln(&out, u.annotationSource(a))
	}
	if len(t.hooks) == 0 {
		if len(t.annotations) == 0 {
			out.WriteString("Only the listed instances are woven.\n")
		}
		return out.String()
	}
	table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "PRIORITY\tSOURCE\tASPECT\tDEFINED\tWOVEN\tACCESS")
	for _, h := range t.hooks {
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\n", h.priority, h.source(), h.name, u.definition(h), u.at(h.pos), u.bindings(t, h))
	}
	table.Flush()
	return out.String()
}

func (u *unit) bindings(t target, h hook) string {
	typ := func(x types.Type) string { return types.TypeString(x, types.RelativeTo(u.pkg)) }
	details := h.ruleDetails()
	if h.dynamic {
		details = append(details, fmt.Sprintf("dynamic (%s)", h.dynamicReason))
		return strings.Join(details, ", ")
	}
	for _, s := range h.slots {
		op := "read"
		if s.read && s.write {
			op = "read/write"
		} else if s.write {
			op = "write"
		}
		if s.name != "" {
			details = append(details, fmt.Sprintf("%s %s %s", op, s.name, typ(t.sig.Params().At(s.index).Type())))
		} else {
			details = append(details, fmt.Sprintf("%s [%d] %s", op, s.index, typ(t.sig.Results().At(s.index).Type())))
		}
	}
	for _, a := range h.reads {
		details = append(details, "read "+a.detail())
	}
	for _, recv := range h.receivers {
		details = append(details, "receiver "+typ(recv))
	}
	return strings.Join(details, ", ")
}

func (h hook) ruleDetails() []string {
	var fields []string
	if h.ann != nil {
		fields = append(fields, h.ann.detail())
	}
	if len(h.excluded) > 0 {
		fields = append(fields, "exclude="+strings.Join(h.excluded, "|"))
	}
	if len(h.patterns) > 0 {
		fields = append(fields, "match="+strings.Join(h.patterns, "|"))
	}
	return fields
}

func (h hook) source() string {
	if h.explicit {
		return "with-priority"
	}
	return "default"
}

// Inspect reports only validated plans in the current working directory.
func Inspect(command, pattern, query string) (string, error) {
	return InspectFrom("", command, "", pattern, query)
}

// InspectDir reports only validated plans under dir. A short symbol must be
// unambiguous within the selected packages.
func InspectDir(dir, command, pattern, query string) (string, error) {
	return InspectFrom(dir, command, "", pattern, query)
}

// InspectFrom limits binding discovery to the dependency graph of from.
// By default it includes declarations under ./... and the selected package.
func InspectFrom(dir, command, from, pattern, query string) (string, error) {
	switch command {
	case "explain", "preview", "usages":
	default:
		return "", fmt.Errorf("unsupported inspect command %q", command)
	}
	plans, err := inspectPlansFrom(dir, nil, from, []string{pattern}, false)
	if err != nil {
		return "", err
	}
	return inspect(plans, command, pattern, query)
}

func inspect(plans []plan, command, pattern, query string) (string, error) {
	if command == "usages" {
		return usages(plans, pattern, query)
	}
	// Resolve the package path before parsing the Go expression. A slash in
	// a qualified path would otherwise look like division in every other package.
	var qualified string
	for _, p := range plans {
		if path := p.pkg.Path(); len(path) > len(qualified) && strings.HasPrefix(query, path+".") {
			qualified = path
		}
	}
	var selected plan
	var view *target
	var diagnostic error
	var matches []string
	for _, p := range plans {
		if qualified != "" && qualified != p.pkg.Path() {
			continue
		}
		// Include declarations without any rules so an unknown type argument
		// is distinguishable from a valid but unwoven instance.
		t, err := p.queryTarget(query)
		if err != nil {
			if diagnostic == nil {
				diagnostic = err
			}
			continue
		}
		if t == nil {
			continue
		}
		if len(t.hooks) == 0 && len(t.annotations) == 0 && len(t.instances) == 0 {
			if len(t.typeArgs) == 0 {
				continue
			}
			// An instance without its own binding uses the declaration-wide rules.
			decl := p.advice[p.info.Defs[t.decl.Name]]
			if len(decl.hooks) == 0 && len(decl.annotations) == 0 {
				diagnostic = fmt.Errorf("instance %s.%s is not woven", p.pkg.Path(), p.targetName(t))
				continue
			}
			t.hooks, t.annotations = decl.hooks, decl.annotations
		}
		matches = append(matches, p.pkg.Path()+"."+p.targetName(t))
		selected, view = p, t
	}
	if len(matches) > 1 {
		return "", ambiguousQuery(query, matches)
	}
	if view == nil {
		if diagnostic != nil {
			return "", diagnostic
		}
		return "", fmt.Errorf("no woven target %q in %s", query, pattern)
	}
	if command == "preview" {
		return selected.preview(*view)
	}
	var out strings.Builder
	for i, v := range view.variants() {
		if i > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(selected.explain(*v))
	}
	return out.String(), nil
}

func ambiguousQuery(query string, matches []string) error {
	slices.Sort(matches)
	return fmt.Errorf("ambiguous %q, qualify the name or narrow the package pattern:\n  %s", query, strings.Join(matches, "\n  "))
}

func usages(plans []plan, pattern, query string) (string, error) {
	uses := map[string][]string{}
	for _, p := range plans {
		for i := range p.targets {
			for _, t := range p.targets[i].variants() {
				full := p.pkg.Path() + "." + p.targetName(t)
				for _, a := range t.annotations {
					n := types.Unalias(a.typ).(*types.Named).Obj()
					key := n.Pkg().Path() + "." + n.Name()
					if query == key || query == n.Name() || query == n.Pkg().Name()+"."+n.Name() {
						uses[key] = append(uses[key], fmt.Sprintf("  %s  %s  bound %s", full, p.annotationSource(a), p.at(a.pos)))
					}
				}
				for _, h := range t.hooks {
					pkg, name := p.aspectIdentity(h)
					key := pkg.Path() + "." + name
					if query != key && query != h.name && query != name && query != pkg.Name()+"."+name {
						continue
					}
					row := fmt.Sprintf("  %s  %s  priority=%d  %s  bound %s", full, h.source(), h.priority, p.at(t.decl.Pos()), p.at(h.pos))
					if fields := h.ruleDetails(); len(fields) > 0 {
						row += "  " + strings.Join(fields, ", ")
					}
					uses[key] = append(uses[key], row)
				}
			}
		}
	}
	if len(uses) == 0 {
		return "", fmt.Errorf("no usages of %q in %s", query, pattern)
	}
	keys := slices.Collect(maps.Keys(uses))
	if len(keys) > 1 {
		return "", ambiguousQuery(query, keys)
	}
	rows := uses[keys[0]]
	slices.Sort(rows)
	return keys[0] + "\n" + strings.Join(rows, "\n") + "\n", nil
}

// Render the selected entry from the complete generated file so helpers
// keep exactly the same names and import aliases as the real build.
func (p plan) preview(selected target) (string, error) {
	if !selected.woven() {
		return fmt.Sprintf("%s.%s: metadata only, no wrapper generated\n", p.pkg.Path(), p.targetName(&selected)), nil
	}
	targets := wovenTargets(p.targets)
	index := slices.IndexFunc(targets, func(t target) bool { return t.decl == selected.decl })
	// The wrapper dispatches all instances, including their providers.
	selected = targets[index]
	data, usedProviders, err := p.entries(targets)
	if err != nil {
		return "", err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "hf_entries.go", data, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	body := selected.decl
	var entry *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if index == 0 {
				entry = fn
				break
			}
			index--
		}
	}
	if entry == nil {
		return "", fmt.Errorf("generated entry missing")
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "package %s\n\n", p.pkg.Name())
	for _, imp := range file.Imports {
		if imp.Name != nil {
			fmt.Fprintf(&out, "import %s %s\n", imp.Name, imp.Path.Value)
		} else {
			fmt.Fprintf(&out, "import %s\n", imp.Path.Value)
		}
	}
	out.WriteString("\n")
	if err := writeMetadata(&out, fset, file, entry); err != nil {
		return "", err
	}
	out.Write(data[fset.Position(entry.Pos()).Offset:fset.Position(entry.End()).Offset])
	out.WriteString("\n\n// Extracted body\n")
	if err := format.Node(&out, p.fset, body); err != nil {
		return "", err
	}
	out.WriteByte('\n')
	for _, prov := range usedProviders {
		label := providerLabel(selected, prov)
		if label == "" {
			continue
		}
		out.WriteString("\n// " + label + "\nvar " + prov.name + " = ")
		if err := format.Node(&out, p.fset, prov.expr); err != nil {
			return "", err
		}
		out.WriteByte('\n')
	}
	return out.String(), nil
}

func providerLabel(t target, prov *provider) string {
	for _, v := range t.variants() {
		for _, a := range v.annotations {
			if a.value == prov {
				return "Annotation"
			}
		}
		for _, h := range v.hooks {
			if h.value == prov {
				return "Provider"
			}
		}
	}
	return ""
}

// Include the metadata and static annotation slots referenced by every
// branch of this wrapper. Do not rely on generated suffixes or case order.
func writeMetadata(out *bytes.Buffer, fs *token.FileSet, file *ast.File, fn *ast.FuncDecl) error {
	used := make(map[string]bool)
	for node := range ast.Preorder(fn) {
		if id, ok := node.(*ast.Ident); ok {
			used[id.Name] = true
		}
	}
	for _, d := range file.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR || !used[gen.Specs[0].(*ast.ValueSpec).Names[0].Name] {
			continue
		}
		if err := format.Node(out, fs, gen); err != nil {
			return err
		}
		out.WriteString("\n\n")
	}
	return nil
}
