package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"iter"
	"slices"
	"strings"
)

// Hoist an expression in its original file, immediately before the marker.
// This keeps its imports, evaluation order and instance shared across Match.
type provider struct {
	file     *source
	spec     *ast.ValueSpec
	expr     ast.Expr
	replace  *ast.Expr
	name     string
	kind     string
	nullable bool
}

type declaration struct {
	*unit
	file                         *source
	spec                         *ast.ValueSpec
	used                         map[*ast.Ident]bool
	hooks                        []hook
	annotations                  []*annotation
	priority                     int
	explicit                     bool
	requireContext, requireError bool
}

func (u *unit) marker(id *ast.Ident) string {
	fn, ok := u.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != RuntimePath {
		return ""
	}
	switch fn.Name() {
	case "Require", "Weave", "OnAnnotation", "Match", "In", "Exclude", "WithAspect", "WithPriority", "WithRequireContext", "WithRequireError", "WithAnnotation":
		return fn.Name()
	}
	return ""
}

// Both the import scan and the type checker look for package-level var _ = f(...).
func bindingCalls(file *ast.File) iter.Seq2[*ast.ValueSpec, *ast.CallExpr] {
	return func(yield func(*ast.ValueSpec, *ast.CallExpr) bool) {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, s := range gen.Specs {
				spec := s.(*ast.ValueSpec)
				if len(spec.Names) != 1 || spec.Names[0].Name != "_" || len(spec.Values) != 1 {
					continue
				}
				call, ok := ast.Unparen(spec.Values[0]).(*ast.CallExpr)
				if !ok {
					continue
				}
				if !yield(spec, call) {
					return
				}
			}
		}
	}
}

func (u *unit) declarations(all []*target) error {
	u.required = make(map[*ast.ValueSpec][]*ast.CallExpr)
	u.crossWeaves = make(map[*ast.CallExpr]*ast.ValueSpec)
	u.providers = nil
	u.listeners = nil
	for _, file := range u.files {
		listenersOnly := u.dependency && file.path != u.binding
		if !listenersOnly {
			if err := u.checkLegacyBindings(file.syntax); err != nil {
				return err
			}
		}
		used := make(map[*ast.Ident]bool)
		for spec, call := range bindingCalls(file.syntax) {
			if listenersOnly && u.marker(callee(call.Fun)) != "OnAnnotation" {
				continue
			}
			if err := u.parseBinding(file, spec, call, used, all); err != nil {
				return err
			}
		}
		for n := range ast.Preorder(file.syntax) {
			id, ok := n.(*ast.Ident)
			if !ok || used[id] {
				continue
			}
			// Check the original sources before appending generated wrappers.
			if strings.HasPrefix(id.Name, bridgePrefix) {
				if obj := u.info.Uses[id]; obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == RuntimePath {
					return u.errorf(id.Pos(), "aop.%s is reserved for generated wrappers", id.Name)
				}
			}
			if marker := u.marker(id); marker != "" && (!listenersOnly || marker == "OnAnnotation") {
				return u.errorf(id.Pos(), "use %s directly in a package-level var _ = aop.Weave(...) or aop.OnAnnotation declaration", id)
			}
		}
	}
	return nil
}

func (u *unit) parseBinding(file *source, spec *ast.ValueSpec, call *ast.CallExpr, used map[*ast.Ident]bool, all []*target) error {
	id := callee(call.Fun)
	if u.marker(id) != "Require" {
		d := declaration{unit: u, file: file, spec: spec, used: used}
		return d.parse(call, false, all)
	}
	used[id] = true
	if call.Ellipsis.IsValid() {
		return u.errorf(id.Pos(), "write Require arguments directly without slice expansion")
	}
	if len(call.Args) == 0 {
		return u.errorf(id.Pos(), "Require needs at least one direct aop.Weave call")
	}
	inners := make([]*ast.CallExpr, 0, len(call.Args))
	for _, arg := range call.Args {
		inner, ok := ast.Unparen(arg).(*ast.CallExpr)
		if !ok || u.marker(callee(inner.Fun)) != "Weave" {
			return u.errorf(id.Pos(), "Require needs a direct aop.Weave call")
		}
		inners = append(inners, inner)
		d := declaration{unit: u, file: file, spec: spec, used: used}
		if err := d.parse(inner, true, all); err != nil {
			return err
		}
	}
	u.required[spec] = inners
	return nil
}

func (d *declaration) parse(call *ast.CallExpr, required bool, all []*target) error {
	id := callee(call.Fun)
	kind := d.marker(id)
	if kind != "Weave" && kind != "OnAnnotation" {
		return nil
	}
	// Older Weave releases used a different Point and wrapper ABI.
	point := d.info.Uses[id].Pkg().Scope().Lookup("Point")
	if point != nil && named(point.Type(), RuntimePath+"/runtime", "Point") {
		return d.errorf(id.Pos(), "aop.%s requires a matching CLI and framework. Please upgrade the HF runtime or use the matching older CLI", kind)
	}
	d.used[id] = true
	if call.Ellipsis.IsValid() {
		return d.errorf(id.Pos(), "write With* options directly without slice expansion")
	}
	listener := kind == "OnAnnotation"
	if listener {
		if err := d.addAspect(&call.Args[0]); err != nil {
			return err
		}
		for _, arg := range call.Args[1:] {
			if err := d.option(arg, true); err != nil {
				return err
			}
		}
		for i := range d.hooks {
			h := &d.hooks[i]
			h.priority, h.explicit = d.priority, d.explicit
			h.requireContext = h.requireContext || d.requireContext
			h.requireError = h.requireError || d.requireError
		}
		return d.register(id)
	}
	selected, cross, err := d.selectTargets(call.Args[0], d.used, all)
	if err != nil {
		return err
	}
	if cross {
		if err := d.validateCrossOptions(id.Pos(), call.Args[1:]); err != nil {
			return err
		}
		d.crossWeaves[call] = d.spec
		return nil
	}
	for _, arg := range call.Args[1:] {
		if err := d.option(arg, false); err != nil {
			return err
		}
	}
	if len(d.hooks) == 0 && (d.explicit || len(d.annotations) == 0) {
		return d.errorf(id.Pos(), "Weave needs WithAspect or WithAnnotation; WithPriority requires WithAspect")
	}
	for i := range d.hooks {
		h := &d.hooks[i]
		h.spec = d.spec
		h.priority, h.explicit = d.priority, d.explicit
		h.requireContext = h.requireContext || d.requireContext
		h.requireError = h.requireError || d.requireError
	}
	for _, s := range selected {
		t := s.target
		if s.ambiguous.IsValid() {
			return d.errorf(s.ambiguous, "cannot determine whether %s at %s implements aop.Aspect; exclude it or choose an exact instance", t.name(), d.at(t.decl.Pos()))
		}
		if err := checkSignature(t.original, d.requireContext, d.requireError); err != nil {
			return d.errorf(id.Pos(), "%s at %s %v", t.name(), d.at(t.decl.Pos()), err)
		}
		for _, h := range d.hooks {
			h.patterns, h.excluded = s.patterns, s.excluded
			t.hooks = append(t.hooks, h)
		}
		for _, a := range d.annotations {
			entry := *a
			entry.batch = len(s.patterns) > 0
			entry.exact = len(t.typeArgs) > 0
			entry.required = required
			t.annotations = append(t.annotations, &entry)
		}
		if required && len(d.hooks) == 0 {
			t.guards = append(t.guards, guard{id.Pos(), d.annotations})
		}
	}
	return nil
}

func (d *declaration) validateCrossOptions(pos token.Pos, args []ast.Expr) error {
	var hasAspect, hasAnnotation, hasPriority bool
	for _, expr := range args {
		c, ok := ast.Unparen(expr).(*ast.CallExpr)
		if !ok || c.Ellipsis.IsValid() {
			return d.errorf(expr.Pos(), "write With* options directly without slice expansion")
		}
		id := callee(c.Fun)
		name := d.marker(id)
		d.used[id] = true
		switch name {
		case "WithAspect":
			if len(c.Args) == 0 {
				return d.errorf(id.Pos(), "WithAspect requires at least one argument")
			}
			hasAspect = true
		case "WithAnnotation":
			if len(c.Args) == 0 {
				return d.errorf(id.Pos(), "WithAnnotation requires at least one argument")
			}
			hasAnnotation = true
		case "WithPriority":
			if hasPriority {
				return d.errorf(id.Pos(), "use at most one WithPriority per declaration")
			}
			if d.info.Types[c.Args[0]].Value == nil {
				return d.errorf(id.Pos(), "WithPriority requires an integer constant")
			}
			hasPriority = true
		case "WithRequireContext", "WithRequireError":
		default:
			return d.errorf(expr.Pos(), "write a direct aop.With* option")
		}
	}
	if !hasAspect && (hasPriority || !hasAnnotation) {
		return d.errorf(pos, "Weave needs WithAspect or WithAnnotation; WithPriority requires WithAspect")
	}
	return nil
}

func (d *declaration) option(expr ast.Expr, listener bool) error {
	c, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || c.Ellipsis.IsValid() {
		return d.errorf(expr.Pos(), "write With* options directly without slice expansion")
	}
	id := callee(c.Fun)
	name := d.marker(id)
	d.used[id] = true
	switch name {
	case "WithAspect", "WithAnnotation":
		if name == "WithAnnotation" && listener {
			return d.errorf(id.Pos(), "OnAnnotation cannot attach annotations")
		}
		if len(c.Args) == 0 {
			return d.errorf(id.Pos(), "%s requires at least one argument", name)
		}
		for i := range c.Args {
			if name == "WithAspect" {
				if err := d.addAspect(&c.Args[i]); err != nil {
					return err
				}
			} else if err := d.addAnnotation(&c.Args[i]); err != nil {
				return err
			}
		}
	case "WithPriority":
		if d.explicit {
			return d.errorf(id.Pos(), "use at most one WithPriority per declaration")
		}
		v := d.info.Types[c.Args[0]].Value
		if v == nil {
			return d.errorf(id.Pos(), "WithPriority requires an integer constant")
		}
		n, _ := constant.Int64Val(constant.ToInt(v)) // go/types has checked assignability to int.
		d.priority, d.explicit = int(n), true
	case "WithRequireContext":
		d.requireContext = true
	case "WithRequireError":
		d.requireError = true
	default:
		return d.errorf(expr.Pos(), "write a direct aop.With* option")
	}
	return nil
}

func checkSignature(sig *types.Signature, requireContext, requireError bool) error {
	if requireContext && !hasContext(sig) {
		return fmt.Errorf("requires first parameter to be context.Context")
	}
	if requireError && !hasError(sig) {
		return fmt.Errorf("requires last result to be error")
	}
	return nil
}

func (d *declaration) hoist(arg *ast.Expr, kind string) *provider {
	p := &provider{file: d.file, spec: d.spec, expr: *arg, replace: arg, kind: kind}
	switch d.info.TypeOf(*arg).Underlying().(type) {
	case *types.Signature, *types.Pointer, *types.Map, *types.Slice, *types.Chan:
		p.nullable = true
	}
	d.providers = append(d.providers, p)
	return p
}

func (u *unit) isNilExpr(expr ast.Expr) bool {
	expr = ast.Unparen(expr)
	if u.info.Types[expr].IsNil() {
		return true
	}
	c, ok := expr.(*ast.CallExpr)
	return ok && len(c.Args) == 1 && u.info.Types[c.Fun].IsType() && u.isNilExpr(c.Args[0])
}

func (d *declaration) addAspect(arg *ast.Expr) error {
	expr := ast.Unparen(*arg)
	typ := d.info.TypeOf(expr)
	h := hook{pos: expr.Pos()}
	if named(typ, RuntimePath, "Func") {
		call, ok := expr.(*ast.CallExpr)
		if !ok || !d.info.Types[call.Fun].IsType() || len(call.Args) != 1 {
			return d.errorf(expr.Pos(), "use aop.Func with a named function")
		}
		id := callee(call.Args[0])
		fn, ok := d.info.Uses[id].(*types.Func)
		if !ok || fn.Signature().Recv() != nil {
			return d.errorf(expr.Pos(), "aop.Func requires a named function, optionally instantiated")
		}
		h.fn = fn
		h.typeArgs = slices.Collect(d.info.Instances[id].TypeArgs.Types())
		h.name = fn.Name()
		if fn.Pkg() != d.pkg {
			h.name = fn.Pkg().Name() + "." + h.name
		}
		h.symbol = fn
	} else {
		if _, ok := typ.Underlying().(*types.Signature); ok {
			return d.errorf(expr.Pos(), "use aop.Func with a named function instead of a function value")
		}
		fn, path, _ := types.LookupFieldOrMethod(typ, false, d.pkg, "Process")
		method, ok := fn.(*types.Func)
		_, iface := typ.Underlying().(*types.Interface)
		if !ok || iface || d.isNilExpr(expr) || !concreteProcess(method) {
			return d.errorf(expr.Pos(), "use a concrete aspect with a directly declared Process method or aop.Func(Trace)")
		}
		switch x := expr.(type) {
		case *ast.Ident, *ast.SelectorExpr:
			v, ok := d.info.Uses[callee(expr)].(*types.Var)
			if !ok || v.Pkg() == nil || v.Parent() != v.Pkg().Scope() {
				return d.errorf(expr.Pos(), "use a package-level concrete aspect variable")
			}
			h.symbol = v
		case *ast.UnaryExpr:
			if _, ok := ast.Unparen(x.X).(*ast.CompositeLit); !ok || x.Op != token.AND {
				return d.errorf(expr.Pos(), "use a pointer literal such as &Policy{}")
			}
		case *ast.CallExpr, *ast.CompositeLit:
		default:
			return d.errorf(expr.Pos(), "use a concrete literal, constructor or package variable")
		}
		h.fn = method.Origin()
		h.typeArgs = receiverArgs(method.Signature())
		h.name = types.TypeString(typ, types.RelativeTo(d.pkg))
		h.value = d.hoist(arg, "aspect")
		h.requirements(typ, path)
	}
	d.hooks = append(d.hooks, h)
	return nil
}

// Promoted concrete methods still have an analyzable implementation.
// An embedded interface or aop.Func would dispatch through a runtime value.
func concreteProcess(method *types.Func) bool {
	sig := method.Signature()
	if !pointAdvice(sig) || sig.Recv() == nil {
		return false
	}
	recv := sig.Recv().Type()
	return !types.IsInterface(recv) && !named(recv, RuntimePath, "Func")
}

// Follow embedded pointers only on the selection path to Process.
// Markers themselves must always be embedded by value.
func (h *hook) requirements(t types.Type, path []int) {
	if ptr, ok := types.Unalias(t).(*types.Pointer); ok && len(path) != 0 {
		t = ptr.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return
	}
	for i := range st.NumFields() {
		f := st.Field(i)
		if !f.Embedded() {
			continue
		}
		switch {
		case named(f.Type(), RuntimePath, "RequireContext"):
			h.requireContext = true
		case named(f.Type(), RuntimePath, "RequireError"):
			h.requireError = true
		case len(path) > 1 && i == path[0]:
			h.requirements(f.Type(), path[1:])
		default:
			h.requirements(f.Type(), nil)
		}
	}
}
