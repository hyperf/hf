package aopcompiler

import (
	"go/ast"
	"go/token"
	"go/types"
)

// Only the new wrapper references can close a cycle in a package that
// already passed go/types. All providers in a marker initialize together.
func (u *unit) checkInitializers(targets []target) error {
	if len(targets) == 0 {
		return nil
	}
	edges := make(map[types.Object][]ast.Node)
	for _, init := range u.info.InitOrder {
		for _, v := range init.Lhs {
			if v.Name() != "_" {
				edges[v] = []ast.Node{init.Rhs}
			}
		}
	}
	groups := make(map[*ast.ValueSpec][]ast.Node)
	for _, p := range u.providers {
		groups[p.spec] = append(groups[p.spec], p.expr)
	}
	// The generated initializer preserves the marker's package dependencies.
	for spec := range groups {
		for _, v := range u.initializerVars(spec) {
			groups[spec] = append(groups[spec], edges[v]...)
		}
	}
	for _, t := range targets {
		fn := u.info.Defs[t.decl.Name]
		for _, v := range t.variants() {
			for _, h := range v.hooks {
				edges[fn] = append(edges[fn], u.hookDependencies(v, h, groups)...)
			}
		}
	}

	refs := make(map[ast.Node][]types.Object)
	for _, t := range targets {
		fn := u.info.Defs[t.decl.Name]
		if pos := u.initCycle(fn, edges, refs); pos.IsValid() {
			return u.errorf(pos, "initialization cycle through woven %s at %s; remove the package-level reference to this target", t.name(), u.at(t.decl.Pos()))
		}
	}
	return nil
}

func (u *unit) hookDependencies(t *target, h hook, groups map[*ast.ValueSpec][]ast.Node) []ast.Node {
	var deps []ast.Node
	if impl := u.advice[h.fn.Origin()]; impl != nil {
		deps = append(deps, impl.decl)
	}
	if h.value != nil {
		deps = append(deps, groups[h.value.spec]...)
	}
	for _, a := range t.boundAnnotations(h) {
		if a.value != nil {
			deps = append(deps, groups[a.value.spec]...)
		} else if a.factory != nil {
			if impl := u.advice[u.info.Uses[a.factory]]; impl != nil && impl.decl.Body != nil {
				deps = append(deps, impl.decl)
			}
		}
	}
	return deps
}

// Recursive calls are legal. A cycle must pass through at least one
// package initializer (an expression) rather than just function bodies.
func (u *unit) initCycle(fn types.Object, edges map[types.Object][]ast.Node, refs map[ast.Node][]types.Object) token.Pos {
	type step struct {
		node       ast.Node
		throughVar bool
	}
	seen := make(map[step]bool)
	var visit func(types.Object, token.Pos) token.Pos
	visit = func(obj types.Object, init token.Pos) token.Pos {
		if obj == fn && init.IsValid() {
			return init
		}
		for _, node := range edges[obj] {
			pos := init
			if _, variable := node.(ast.Expr); variable && !pos.IsValid() {
				pos = node.Pos()
			}
			key := step{node, pos.IsValid()}
			if seen[key] {
				continue
			}
			seen[key] = true
			if _, ok := refs[node]; !ok {
				refs[node] = u.initializerRefs(node)
			}
			for _, ref := range refs[node] {
				if cycle := visit(ref, pos); cycle.IsValid() {
					return cycle
				}
			}
		}
		return token.NoPos
	}
	return visit(fn, token.NoPos)
}

// Cross-package providers are initialized with the target package's variables,
// before its init functions. A read of that package's state here can capture
// a different value than the same expression in the declaring package.
func (d crossDecl) checkTargetInit() error {
	for _, option := range d.call.Args[1:] {
		call, ok := ast.Unparen(option).(*ast.CallExpr)
		if !ok {
			continue
		}
		switch d.marker(callee(call.Fun)) {
		case "WithAspect", "WithAnnotation":
			for _, arg := range call.Args {
				if err := d.checkInitializerExpr(arg); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (d crossDecl) checkInitializerExpr(expr ast.Expr) error {
	// Providers and callbacks stored in a literal run later. Constructors
	// may immediately invoke their function arguments, including literals.
	invoked := make(map[ast.Expr]bool)
	mark := func(e ast.Expr) {
		if lit, ok := ast.Unparen(e).(*ast.FuncLit); ok {
			invoked[lit] = true
		} else if id := callee(e); id != nil {
			invoked[id] = true
		}
	}
	var err error
	ast.Inspect(expr, func(n ast.Node) bool {
		if err != nil {
			return false
		}
		if e, ok := n.(ast.Expr); ok {
			if tv := d.info.Types[e]; tv.Value != nil || tv.IsType() {
				return false
			}
		}
		switch x := n.(type) {
		case *ast.FuncLit:
			return invoked[x]
		case *ast.CallExpr:
			if !d.info.Types[x.Fun].IsType() {
				mark(x.Fun)
				for _, a := range x.Args {
					mark(a)
				}
			}
		case *ast.Ident:
			obj := d.info.Uses[x]
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != d.targetPkg {
				return true
			}
			_, variable := obj.(*types.Var)
			_, function := obj.(*types.Func)
			if variable && obj.Parent() == obj.Pkg().Scope() || function && invoked[x] {
				err = d.errorf(x.Pos(), "cross-package Weave evaluates %s.%s before init runs in %s; use a constant, an independent package or a runtime provider", obj.Pkg().Name(), obj.Name(), d.targetPkg)
			}
		}
		return true
	})
	return err
}
