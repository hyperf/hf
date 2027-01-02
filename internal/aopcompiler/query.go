package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

// Resolve only after finding the declaration. Files in another package
// selected by ./... need not know the query's types or import aliases.
func (u *unit) queryTarget(query string) (*target, error) {
	short := strings.TrimPrefix(query, u.pkg.Path()+".")
	expr, err := parser.ParseExprFrom(u.fset, "", short, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("invalid target syntax %q: %w", query, err)
	}
	base, exact := unwrapInstantiation(expr)
	var name string
	var method *ast.SelectorExpr
	switch x := base.(type) {
	case *ast.Ident:
		name = x.Name
	case *ast.SelectorExpr:
		recv := ast.Unparen(x.X)
		if ptr, ok := recv.(*ast.StarExpr); ok {
			recv = ast.Unparen(ptr.X)
		} else {
			method = x
		}
		recv, indexed := unwrapInstantiation(recv)
		if id, ok := recv.(*ast.Ident); ok {
			recvName, aliasPtr, aliasExact := u.resolveReceiverAlias(id.Name)
			if aliasPtr && method == nil {
				return nil, fmt.Errorf("invalid target %q: %s is already a pointer type", query, id.Name)
			}
			name = recvName + "." + x.Sel.Name
			exact = exact || aliasExact
			if aliasPtr {
				method = nil
			}
		}
		exact = exact || indexed
	}
	if name == "" {
		return nil, fmt.Errorf("invalid target syntax %q: expected a function or method expression", query)
	}
	for _, t := range u.advice {
		if !t.matches(name) {
			continue
		}
		if !exact {
			return t, nil
		}
		// Accept Store[int].At[string] for a pointer receiver as well.
		if method != nil {
			if _, pointer := types.Unalias(t.sig.Recv().Type()).(*types.Pointer); pointer {
				method.X = &ast.StarExpr{Star: method.X.Pos(), X: method.X}
			}
		}
		return u.queryInstance(t, expr, short)
	}
	return nil, nil
}

// resolveReceiverAlias maps a local receiver type alias (e.g. type Alias = *Store[int])
// back to its declaring type name so queries can reuse alias spellings from bindings.
func (u *unit) resolveReceiverAlias(name string) (declName string, isPtr, exact bool) {
	obj, ok := u.pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !obj.IsAlias() {
		return name, false, false
	}
	alias, isAlias := obj.Type().(*types.Alias)
	typ := types.Unalias(obj.Type())
	if ptr, ok := typ.(*types.Pointer); ok {
		isPtr = true
		typ = types.Unalias(ptr.Elem())
	}
	n, ok := typ.(*types.Named)
	if !ok || n.Obj().Pkg() != u.pkg {
		return name, false, false
	}
	return n.Obj().Name(), isPtr, n.TypeArgs().Len() > 0 && (!isAlias || alias.TypeParams().Len() == 0)
}

// Reuse Weave's instantiation semantics. A temporary target keeps speculative
// queries (including gen for a new instance) out of the validated plan.
func (u *unit) queryInstance(t *target, expr ast.Expr, query string) (*target, error) {
	tmp := *t
	tmp.instances = slices.Clip(t.instances)
	view := unit{fset: u.fset, pkg: u.pkg, advice: map[types.Object]*target{u.info.Defs[t.decl.Name]: &tmp}}
	check := func(pos token.Pos) (*target, error) {
		view.info = types.Info{
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
			Instances:  map[*ast.Ident]types.Instance{},
		}
		if err := types.CheckExpr(u.fset, u.pkg, pos, expr, &view.info); err != nil {
			return nil, err
		}
		inst, _, err := view.directTarget(expr)
		if err != nil {
			return nil, err
		}
		if inst == nil || len(inst.typeArgs) == 0 || len(inst.typeArgs) != len(bodyParams(t.sig)) {
			return nil, fmt.Errorf("expected a complete generic instance")
		}
		return inst, nil
	}
	inst, err := check(token.NoPos)
	if err == nil {
		return inst, nil
	}
	var origin string
	resolved := len(view.info.Uses)
	for _, file := range u.files {
		candidate, e := check(file.syntax.Package)
		if e != nil {
			// A file that knows an import alias can report a missing member
			// or type constraint instead of the package-scope "undefined".
			if n := len(view.info.Uses); n > resolved {
				err, resolved = e, n
			}
			continue
		}
		if inst != nil && candidate != inst {
			return nil, fmt.Errorf("ambiguous type arguments in %q in %s and %s: use distinct import aliases", query, origin, file.path)
		}
		inst, origin = candidate, file.path
	}
	if inst == nil {
		return nil, fmt.Errorf("cannot resolve type arguments for %q: %w", query, err)
	}
	return inst, nil
}

// Use the declaration object, not the AST name: snapshots run after the
// original body has been extracted to a generated helper.
func (u *unit) targetName(t *target) string {
	name := u.info.Defs[t.decl.Name].Name()
	if len(t.typeArgs) == 0 {
		if recv := t.sig.Recv(); recv != nil {
			return receiverName(recv) + "." + name
		}
		return name
	}
	fileAliases := u.singleFileAliases(t, u.importOwners())
	var ambiguous bool
	expr := t.expr(name, func(pkg *types.Package) string {
		if pkg == u.pkg {
			return ""
		}
		if alias := fileAliases[pkg]; alias != "" {
			return alias
		}
		ambiguous = true
		return pkg.Path()
	})
	if ambiguous {
		expr += " (use distinct import aliases to query this instance)"
	}
	return expr
}

// expr spells a concrete function or method expression, preserving the
// receiver's pointer and both its type arguments and the method's.
func (t *target) expr(name string, qualifier types.Qualifier) string {
	if recv := t.sig.Recv(); recv != nil {
		r := types.TypeString(recv.Type(), qualifier)
		if strings.HasPrefix(r, "*") {
			r = "(" + r + ")"
		}
		name = r + "." + name
	}
	if len(t.typeArgs) == 0 {
		return name
	}
	var args []string
	for _, typ := range t.typeArgs[t.original.RecvTypeParams().Len():] {
		args = append(args, types.TypeString(typ, qualifier))
	}
	if len(args) != 0 {
		name += "[" + strings.Join(args, ", ") + "]"
	}
	return name
}

// Import names are file-scoped. A CLI query has no source file, so only
// use aliases that denote the same package everywhere they appear.
func (u *unit) importOwners() map[string]*types.Package {
	owners := make(map[string]*types.Package)
	for _, f := range u.files {
		for _, spec := range f.syntax.Imports {
			imp := u.info.PkgNameOf(spec)
			if imp == nil || imp.Name() == "_" || imp.Name() == "." {
				continue
			}
			name := imp.Name()
			if prev, seen := owners[name]; seen && prev != imp.Imported() {
				owners[name] = nil
			} else {
				owners[name] = imp.Imported()
			}
		}
	}
	return owners
}

// Prefer one file's unambiguous import aliases when that file can qualify every
// external package in the target's type arguments so the result is directly queryable.
func (u *unit) singleFileAliases(t *target, owners map[string]*types.Package) map[*types.Package]string {
	needed := make(map[*types.Package]bool)
	collect := func(typ types.Type) {
		_ = walkType(typ, func(cur types.Type) error {
			if named, ok := cur.(interface{ Obj() *types.TypeName }); ok {
				if pkg := named.Obj().Pkg(); pkg != nil && pkg != u.pkg {
					needed[pkg] = true
				}
			}
			return nil
		})
	}
	if recv := t.sig.Recv(); recv != nil {
		collect(recv.Type())
	}
	for _, arg := range t.typeArgs {
		collect(arg)
	}
	if len(needed) == 0 {
		return nil
	}
	for _, f := range u.files {
		aliases := make(map[*types.Package]string, len(needed))
		for _, spec := range f.syntax.Imports {
			imp := u.info.PkgNameOf(spec)
			if imp == nil || !needed[imp.Imported()] || owners[imp.Name()] != imp.Imported() {
				continue
			}
			if _, ok := aliases[imp.Imported()]; !ok {
				aliases[imp.Imported()] = imp.Name()
			}
		}
		if len(aliases) == len(needed) {
			return aliases
		}
	}
	return nil
}
