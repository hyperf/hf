package aopcompiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/module"
)

type crossDecl struct {
	*unit
	file      *source
	call      *ast.CallExpr
	pos       token.Position
	targetPkg string
	required  bool
}

// Resolve the same objects as the compiler. Load export data only for
// imports of packages with potential cross-package bindings. Reuse it
// across declarations and test variants in this build.
type crossScan struct {
	*dependencies
	test string
}

func (s *crossScan) check(u *unit, path string, names []string, dir string) error {
	var files []*ast.File
	missing := map[string]bool{}
	var importsTest bool
	for _, name := range names {
		filename := filepath.Join(dir, name)
		var tree *ast.File
		for _, f := range u.files {
			if f.path == filename {
				tree = f.syntax
				break
			}
		}
		if tree == nil {
			var err error
			tree, err = parser.ParseFile(u.fset, filename, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
		}
		for _, imp := range tree.Imports {
			id, _ := strconv.Unquote(imp.Path.Value)
			if id == s.test && s.test != "" {
				importsTest = true
			}
			if id != "C" && id != "unsafe" && module.CheckImportPath(id) == nil && s.archives[id] == "" {
				missing[id] = true
			}
		}
		// Only package declarations and the closures they contain can
		// contribute names to the expression being moved.
		for _, d := range tree.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				fn.Body = nil
			}
		}
		files = append(files, tree)
	}
	if len(missing) > 0 {
		data, err := goList(s.dir, s.flags, slices.Sorted(maps.Keys(missing)), "-e", "-export", "-json=ImportPath,Export")
		if err != nil {
			return err
		}
		pkgs, err := decodePackages(s.dir, s.flags, data)
		if err != nil {
			return err
		}
		for _, p := range pkgs {
			s.archives[p.ImportPath] = p.Export
		}
	}
	archives := s.archives
	if s.test != "" && importsTest {
		data, err := goList(s.dir, s.flags, []string{s.test}, "-e", "-test", "-export", "-json=ImportPath,ForTest,Export")
		if err != nil {
			return err
		}
		pkgs, err := decodePackages(s.dir, s.flags, data)
		if err != nil {
			return err
		}
		for _, p := range pkgs {
			if p.ForTest == s.test && strings.HasPrefix(p.ImportPath, s.test+" [") && p.Export != "" {
				archives = maps.Clone(archives)
				archives[s.test] = p.Export
				break
			}
		}
	}
	arch := os.Getenv("GOARCH")
	if arch == "" {
		arch = runtime.GOARCH
	}
	u.info = types.Info{
		Uses:       map[*ast.Ident]types.Object{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Scopes:     map[ast.Node]*types.Scope{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	// Unrelated declarations may still be awaiting code generation. The
	// compiler diagnoses them. Never move an unresolved expression.
	cfg := types.Config{Importer: archiveImporter(u.fset, archives, nil), Sizes: types.SizesFor("gc", arch), FakeImportC: true, Error: func(error) {}}
	u.pkg, _ = cfg.Check(path, u.fset, files, &u.info)
	return nil
}

func (u *unit) crossTarget(expr ast.Expr) (string, error) {
	if _, path, _, ok, err := u.parseMatcherChain(expr, make(map[*ast.Ident]bool)); ok || err != nil {
		return path, err
	}
	id := callee(expr)
	fn, ok := u.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return "", u.errorf(expr.Pos(), "Weave target must be a concrete function, method expression, or Match(...)")
	}
	if err := u.checkTargetSelection(expr, fn); err != nil {
		return "", err
	}
	return fn.Pkg().Path(), nil
}

func (s *crossScan) collect(u *unit, path, dir string, names []string) ([]crossDecl, error) {
	var decls []crossDecl
	for _, f := range u.files {
		for _, outer := range bindingCalls(f.syntax) {
			id := callee(outer.Fun)
			if id == nil || (id.Name != "Weave" && id.Name != "Require") {
				continue
			}
			required := id.Name == "Require"
			calls := []ast.Expr{outer}
			if required {
				calls = outer.Args
			}
			for _, arg := range calls {
				call, ok := ast.Unparen(arg).(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					continue
				}
				target := call.Args[0]
				// An unqualified identifier cannot name a foreign function
				// without a dot import.
				_, plain := ast.Unparen(target).(*ast.Ident)
				if plain && !slices.ContainsFunc(f.syntax.Imports, func(i *ast.ImportSpec) bool { return i.Name != nil && i.Name.Name == "." }) {
					continue
				}
				if u.pkg == nil {
					if err := s.check(u, path, names, dir); err != nil {
						return nil, err
					}
				}
				if required && u.marker(id) != "Require" {
					if u.info.Uses[id] == nil {
						return nil, u.errorf(outer.Pos(), "cannot resolve AOP binding")
					}
					break
				}
				fn := callee(call.Fun)
				if u.marker(fn) != "Weave" {
					if fn != nil && fn.Name == "Weave" && u.info.Uses[fn] == nil {
						return nil, u.errorf(call.Pos(), "cannot resolve AOP binding")
					}
					continue
				}
				pkg, err := u.crossTarget(target)
				if err != nil {
					return nil, err
				}
				if pkg == "" || pkg == path {
					continue
				}
				decls = append(decls, crossDecl{u, f, call, u.fset.PositionFor(call.Pos(), false), pkg, required})
			}
		}
	}
	return decls, nil
}

type crossBundle struct {
	targetPkg   string
	graph       map[string][]string
	aliasCycles map[string]bool
	imports     map[string]string
	impOrigin   map[string]token.Position
	reserved    map[string]bool
	declared    map[string]bool
	decls       []crossDecl
	source      []byte
}

func synthesizeCrossBindings(decls []crossDecl, pkgs map[string]listedPackage, graph map[string][]string) (map[string]*crossBundle, error) {
	slices.SortFunc(decls, func(a, b crossDecl) int {
		if c := strings.Compare(a.pkg.Path(), b.pkg.Path()); c != 0 {
			return c
		}
		if c := strings.Compare(a.file.path, b.file.path); c != 0 {
			return c
		}
		return int(a.call.Pos() - b.call.Pos())
	})
	bundles := map[string]*crossBundle{}
	for _, d := range decls {
		if err := validateCrossTargetPkg(d, pkgs); err != nil {
			return nil, err
		}
		b := bundles[d.targetPkg]
		if b == nil {
			b = &crossBundle{targetPkg: d.targetPkg, imports: map[string]string{}, impOrigin: map[string]token.Position{}, reserved: map[string]bool{}}
			bundles[d.targetPkg] = b
		}
		b.decls = append(b.decls, d)
	}
	// Check the completed graph, including edges introduced by other targets.
	paths := slices.Sorted(maps.Keys(bundles))
	for _, path := range paths {
		b := bundles[path]
		b.graph, b.aliasCycles = graph, make(map[string]bool)
		if err := b.render(pkgs[path]); err != nil {
			return nil, err
		}
		graph[path] = append(graph[path], slices.Sorted(maps.Keys(b.imports))...)
	}
	for _, path := range paths {
		b := bundles[path]
		for _, imp := range slices.Sorted(maps.Keys(b.imports)) {
			if cycle := findImportCycle(path, imp, graph); len(cycle) > 0 {
				return nil, fmt.Errorf("%s: cross-package Weave on %s introduces an import cycle (%s); move the aspect or annotation into a package that does not depend on %s", b.impOrigin[imp], path, strings.Join(cycle, " -> "), path)
			}
		}
	}
	return bundles, nil
}

func validateCrossTargetPkg(d crossDecl, pkgs map[string]listedPackage) error {
	if module.CheckImportPath(d.targetPkg) != nil || strings.Contains(d.targetPkg, "...") {
		return fmt.Errorf("%s: invalid cross-package AOP target %q", d.pos, d.targetPkg)
	}
	if runtimePackage(d.targetPkg) {
		return fmt.Errorf("%s: unsupported cross-package AOP target %q", d.pos, d.targetPkg)
	}
	p, ok := pkgs[d.targetPkg]
	if !ok {
		return fmt.Errorf("%s: cross-package AOP target %q is not in the current build", d.pos, d.targetPkg)
	}
	if p.Module == nil || p.Dir == "" || p.Name == "" || p.ImportPath == "command-line-arguments" {
		return fmt.Errorf("%s: unsupported cross-package AOP target %q (Go standard library and non-module packages cannot be woven)", d.pos, d.targetPkg)
	}
	return nil
}

func findImportCycle(targetPkg, start string, graph map[string][]string) []string {
	if start == targetPkg {
		return []string{targetPkg, targetPkg}
	}
	prev := map[string]string{start: targetPkg}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range graph[cur] {
			if next == targetPkg {
				path := []string{targetPkg}
				for node := cur; node != targetPkg; node = prev[node] {
					path = append(path, node)
				}
				path = append(path, targetPkg)
				slices.Reverse(path)
				return path
			}
			if _, seen := prev[next]; !seen {
				prev[next] = cur
				queue = append(queue, next)
			}
		}
	}
	return nil
}

func (b *crossBundle) qualifier(path string, pos token.Position) string {
	if path == b.targetPkg {
		return ""
	}
	if alias, ok := b.imports[path]; ok {
		return alias
	}
	alias := "hf_aop"
	if path != RuntimePath {
		alias = "hf_ext" + strconv.Itoa(len(b.imports))
	}
	for b.reserved[alias] {
		alias += "_"
	}
	b.reserved[alias] = true
	b.imports[path] = alias
	b.impOrigin[path] = pos
	return alias
}

// The Go build cache hashes the overlay contents before the compiler sees
// -trimpath. Keep the source name independent of the checkout directory.
func (d crossDecl) sourceName() string {
	return d.pkg.Path() + "/" + filepath.Base(d.pos.Filename)
}

func (b *crossBundle) render(p listedPackage) error {
	// Imports share a namespace with package declarations and must remain
	// visible inside any closures copied with the binding.
	b.declared = map[string]bool{}
	for _, name := range slices.Concat(p.GoFiles, p.CgoFiles) {
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				if fn.Recv == nil {
					b.declared[fn.Name.Name] = true
				}
				continue
			}
			for _, spec := range decl.(*ast.GenDecl).Specs {
				switch x := spec.(type) {
				case *ast.TypeSpec:
					b.declared[x.Name.Name] = true
				case *ast.ValueSpec:
					for _, id := range x.Names {
						b.declared[id.Name] = true
					}
				}
			}
		}
	}
	maps.Copy(b.reserved, b.declared)
	for _, d := range b.decls {
		for n := range ast.Preorder(d.call) {
			if id, ok := n.(*ast.Ident); ok {
				b.reserved[id.Name] = true
			}
		}
	}
	var body bytes.Buffer
	for i, d := range b.decls {
		expr, err := d.move(b)
		if err != nil {
			return err
		}
		if d.required {
			expr = b.qualifier(RuntimePath, d.pos) + ".Require(" + expr + ")"
		}
		// A column keeps distinct blocks on the same line ordered in Go 1.26 cover.
		fmt.Fprintf(&body, "//line %s:%d:1\nvar _ = %s\n", d.directiveName(i), d.pos.Line, expr)
	}
	buildTag := "go1.26"
	if slices.ContainsFunc(b.decls, crossDecl.usesGenericMethod) {
		buildTag = "go1.27"
	}
	var file bytes.Buffer
	fmt.Fprintf(&file, "// Code generated by hf aop; DO NOT EDIT.\n//go:build %s\n\npackage %s\n\nimport (\n", buildTag, p.Name)
	for _, path := range slices.Sorted(maps.Keys(b.imports)) {
		fmt.Fprintf(&file, "\t%s %q\n", b.imports[path], path)
	}
	file.WriteString(")\n\n")
	file.Write(body.Bytes())
	b.source = file.Bytes()
	return nil
}

func (d crossDecl) usesGenericMethod() bool {
	for node := range ast.Preorder(d.call) {
		if id, ok := node.(*ast.Ident); ok {
			if fn, ok := d.info.Uses[id].(*types.Func); ok && genericMethod(fn.Origin().Signature()) {
				return true
			}
		}
	}
	return false
}

// Keep the original syntax, including generic arguments, variadics and
// closure scopes. Only rewrite references crossing a package boundary.
func (d crossDecl) move(b *crossBundle) (string, error) {
	if b.declared["init"] {
		if err := d.checkTargetInit(); err != nil {
			return "", err
		}
	}
	f := d.fset.File(d.call.Pos())
	offset := f.Offset(d.call.Pos())
	var out bytes.Buffer
	replace := func(n ast.Node, text string) {
		out.Write(d.file.data[offset:f.Offset(n.Pos())])
		out.WriteString(text)
		offset = f.Offset(n.End())
	}
	var err error
	qualify := func(pkg *types.Package) string {
		if pkg == d.pkg {
			err = d.errorf(d.call.Pos(), "cross-package Weave cannot reference package-local types")
			return ""
		}
		return b.qualifier(pkg.Path(), d.pos)
	}
	// A method selected through a re-exported alias must refer to the
	// declaring package, without importing the re-exporter back into it.
	var receiver ast.Expr
	target, _ := unwrapInstantiation(d.call.Args[0])
	if sel, ok := target.(*ast.SelectorExpr); ok && d.info.Selections[sel] != nil {
		receiver = ast.Unparen(sel.X)
		if ptr, ok := receiver.(*ast.StarExpr); ok {
			receiver = ast.Unparen(ptr.X)
		}
	}
	convType := map[ast.Expr]bool{}
	embedded := map[ast.Expr]bool{}
	var inArg ast.Expr
	for node := range ast.Preorder(d.call) {
		if f.Offset(node.Pos()) < offset {
			continue
		}
		if call, ok := node.(*ast.CallExpr); ok {
			if d.marker(callee(call.Fun)) == "In" && len(call.Args) == 1 {
				inArg = call.Args[0]
			} else if d.info.Types[call.Fun].IsType() {
				convType[ast.Unparen(call.Fun)] = true
			}
		}
		if node == inArg {
			replace(node, strconv.Quote(b.targetPkg))
			continue
		}
		if st, ok := node.(*ast.StructType); ok {
			for _, field := range st.Fields.List {
				if len(field.Names) == 0 {
					base := field.Type
					if ptr, ok := base.(*ast.StarExpr); ok {
						base = ptr.X
					}
					embedded[base] = true
				}
			}
		}
		if expr, ok := node.(ast.Expr); ok && d.info.Types[expr].IsType() {
			t := d.info.TypeOf(expr)
			if e := d.checkMovedType(b, expr.Pos(), t); e != nil {
				return "", e
			}
			if alias, ok := t.(*types.Alias); ok && (expr == receiver || d.expandAlias(b, alias)) {
				moved, e := d.movedAlias(b, expr.Pos(), alias, embedded[expr])
				if e != nil {
					return "", e
				}
				name := types.TypeString(moved, qualify)
				if expr == receiver || convType[expr] {
					name = "(" + name + ")"
				}
				replace(expr, name)
				continue
			}
		}
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok {
				if pkg, ok := d.info.Uses[id].(*types.PkgName); ok {
					if pkg.Imported().Path() == b.targetPkg {
						if e := d.shadow(sel.Pos(), sel.Sel.Name, false, b); e != nil {
							return "", e
						}
						replace(sel, sel.Sel.Name)
					} else {
						replace(sel, qualify(pkg.Imported())+"."+sel.Sel.Name)
					}
				}
			}
			continue
		}
		id, ok := node.(*ast.Ident)
		if !ok {
			continue
		}
		obj := d.info.Uses[id]
		if obj != nil && obj.Parent() == types.Universe && b.declared[id.Name] {
			return "", d.errorf(id.Pos(), "target package shadows predeclared %s", id.Name)
		}
		if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
			continue
		}
		if obj.Pkg() != d.pkg {
			// A selector's Sel is already qualified. Only a dot import
			// introduces an unqualified object from another package.
			if prefix := qualify(obj.Pkg()); prefix != "" {
				replace(id, prefix+"."+id.Name)
			}
			continue
		}
		switch x := obj.(type) {
		case *types.Const:
			if x.Val().Kind() == constant.Bool {
				if e := d.shadow(id.Pos(), x.Val().ExactString(), true, b); e != nil {
					return "", e
				}
			}
			var typeName string
			if typ := unaliasMoved(x.Type()); !isUntypedBasic(typ) {
				if named, ok := typ.(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg() != d.pkg && named.Obj().Pkg().Path() != b.targetPkg && !named.Obj().Exported() {
					return "", d.errorf(id.Pos(), "cannot move constant %s of unexported type %s", x.Name(), x.Type())
				}
				if e := d.checkMovedType(b, id.Pos(), typ); e != nil {
					return "", e
				}
				typeName = types.TypeString(typ, qualify)
			}
			value, e := constantSource(x, typeName)
			if e != nil {
				return "", d.errorf(id.Pos(), "%v", e)
			}
			replace(id, value)
			continue
		}
		return "", d.errorf(id.Pos(), "cross-package Weave cannot reference package-local symbol %s", id)
	}
	out.Write(d.file.data[offset:f.Offset(d.call.End())])
	if err != nil {
		return "", err
	}
	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return "", d.errorf(d.call.Pos(), "format cross-package Weave: %v", err)
	}
	return string(formatted), nil
}

// Dropping a qualifier can capture a closure variable. Inlining a
// constant may likewise introduce a conversion to a shadowed builtin.
func (d crossDecl) shadow(pos token.Pos, name string, builtin bool, b *crossBundle) error {
	scope := d.pkg.Scope().Innermost(pos)
	if scope != nil {
		_, obj := scope.LookupParent(name, pos)
		if obj != nil && obj.Pos() >= d.call.Pos() && obj.Pos() < d.call.End() {
			return d.errorf(pos, "local declaration shadows %s in cross-package binding", name)
		}
	}
	if builtin && b.declared[name] {
		return d.errorf(pos, "target package shadows predeclared %s", name)
	}
	return nil
}

// Package identity is part of unexported field and method names.
func (d crossDecl) checkMovedType(b *crossBundle, pos token.Pos, t types.Type) error {
	return walkType(t, func(cur types.Type) error {
		// TypeString preserves nested aliases. Check those names as
		// well as any names introduced by expanding the outer alias.
		if typ, ok := cur.(interface{ Obj() *types.TypeName }); ok {
			if pkg := typ.Obj().Pkg(); pkg == nil {
				if err := d.shadow(pos, typ.Obj().Name(), true, b); err != nil {
					return err
				}
			} else if pkg.Path() == b.targetPkg {
				if err := d.shadow(pos, typ.Obj().Name(), false, b); err != nil {
					return err
				}
			}
		}
		switch x := cur.(type) {
		case *types.Basic:
			if x.Kind() == types.Invalid || x.Kind() == types.UnsafePointer {
				return nil
			}
			return d.shadow(pos, x.Name(), true, b)
		case *types.Alias:
			return d.checkMovedType(b, pos, types.Unalias(x))
		case *types.Struct:
			for field := range x.Fields() {
				if !field.Exported() {
					return d.errorf(pos, "cannot move unexported field %s across packages", field.Name())
				}
			}
		case *types.Interface:
			for m := range x.ExplicitMethods() {
				if !m.Exported() {
					return d.errorf(pos, "cannot move unexported method %s across packages", m.Name())
				}
			}
		}
		return nil
	})
}

var movedUnaliaser = typeMapper{origin: func(n *types.Named) *types.Named { return n }}

func unaliasMoved(t types.Type) types.Type {
	return movedUnaliaser.apply(t)
}

func isUntypedBasic(t types.Type) bool {
	basic, ok := t.(*types.Basic)
	return ok && basic.Info()&types.IsUntyped != 0
}

func constantSource(c *types.Const, typeName string) (string, error) {
	typ, ok := c.Type().Underlying().(*types.Basic)
	v := c.Val()
	if !ok || v.Kind() == constant.Unknown {
		return "", fmt.Errorf("cannot move constant %s of type %s", c.Name(), c.Type())
	}
	value := v.ExactString()
	switch {
	case v.Kind() == constant.Complex || typ.Kind() == types.UntypedComplex:
		value = "(" + floatSource(constant.Real(v)) + " + (" + floatSource(constant.Imag(v)) + ")*1i)"
	case v.Kind() == constant.Float || typ.Kind() == types.UntypedFloat:
		value = floatSource(v)
	case v.Kind() == constant.Int && typ.Kind() == types.UntypedRune:
		value = "('\\x00' + " + value + ")"
	}
	if typeName != "" {
		return typeName + "(" + value + ")", nil
	}
	return "(" + value + ")", nil
}

func floatSource(v constant.Value) string {
	if x, ok := constant.Val(v).(*big.Float); ok {
		return x.Text('x', -1)
	}
	return "(" + constant.Num(v).ExactString() + ".0 / " + constant.Denom(v).ExactString() + ".0)"
}
