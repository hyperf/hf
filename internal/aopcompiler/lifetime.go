package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/types"
)

// A method expression passes its receiver as an extra leading argument.
func (u *unit) paramIndex(call *ast.CallExpr, arg int) int {
	base, _ := unwrapInstantiation(call.Fun)
	if sel, ok := base.(*ast.SelectorExpr); ok {
		if selection := u.info.Selections[sel]; selection != nil && selection.Kind() == types.MethodExpr {
			return arg - 1
		}
	}
	return arg
}

// A function argument need not run before its caller returns. Only accept a
// captured Point when the callback is invoked directly in the callee's body,
// or is the synchronous loader of HF's concrete cache.Store.
func (b *pointBinder) synchronousCallback(call *ast.CallExpr, lit *ast.FuncLit, subst substitution) bool {
	u := b.u
	index := exprIndex(call.Args, lit)
	if index < 0 {
		return false
	}
	var body *ast.BlockStmt
	var sig *types.Signature
	if f, ok := ast.Unparen(call.Fun).(*ast.FuncLit); ok {
		body = f.Body
		sig, _ = u.info.TypeOf(f).(*types.Signature)
	} else {
		id := callee(call.Fun)
		f, ok := u.info.Uses[id].(*types.Func)
		if !ok {
			return false
		}
		index = u.paramIndex(call, index)
		sig = f.Origin().Signature()
		if sig.Recv() != nil && f.Name() == "Remember" && index == 3 {
			if ptr, ok := types.Unalias(sig.Recv().Type()).(*types.Pointer); ok && named(ptr.Elem(), cachePath, "Store") {
				return u.synchronousCacheLoader()
			}
		}
		if helper := u.advice[f.Origin()]; helper != nil && !helper.wovenFor(b.helperSubstitution(id, f, sig, subst)) {
			body = helper.decl.Body
		}
	}
	if sig == nil || body == nil || index < 0 || index >= sig.Params().Len() || (sig.Variadic() && index == sig.Params().Len()-1) {
		return false
	}
	param := sig.Params().At(index)
	if _, ok := param.Type().Underlying().(*types.Signature); !ok {
		return false
	}
	safe := true
	ast.PreorderStack(body, nil, func(n ast.Node, stack []ast.Node) bool {
		if !safe {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok || u.info.Uses[id] != param {
			return true
		}
		// A nil check cannot publish a callback. Go only permits
		// comparisons of a function value with nil.
		parent, _ := enclosing(stack)
		if _, ok := parent.(*ast.BinaryExpr); ok {
			return true
		}
		direct := directCall(id, stack)
		if direct == nil {
			safe = false
			return false
		}
		for _, node := range stack {
			switch s := node.(type) {
			case *ast.FuncLit:
				safe = false
			case *ast.GoStmt:
				if s.Call == direct {
					safe = false
				}
			case *ast.DeferStmt:
				if s.Call == direct {
					safe = false
				}
			}
		}
		return safe
	})
	return safe
}

const cachePath = "github.com/hyperf/hf/cache"

// Remember forwards the loader to fill on a miss. A wrapper around either
// method can retain the closure, even when the original calls it inline.
func (u *unit) synchronousCacheLoader() bool {
	owner := u
	if u.pkg.Path() != cachePath {
		if pkg := u.deps.listed[cachePath]; pkg != nil && !pkg.local && !pkg.bound {
			return true // Dependencies are woven only through explicit bindings.
		}
		var err error
		owner, err = u.helperUnit(cachePath)
		if err != nil {
			return false
		}
	}
	for fn, t := range owner.advice {
		if (fn.Name() != "Remember" && fn.Name() != "fill") || !t.woven() || t.original.Recv() == nil {
			continue
		}
		if ptr, ok := types.Unalias(t.original.Recv().Type()).(*types.Pointer); ok && named(ptr.Elem(), cachePath, "Store") {
			return false
		}
	}
	return true
}

// Opaque calls can use full slots while Process runs. Deferred code, however,
// must be proven read-only. Load the actual helper body for imported functions
// and check it without inferring slots from another package's type identities.
func (b *pointBinder) checkDeferredHelper(call *ast.CallExpr, index int, outer substitution) error {
	id := callee(call.Fun)
	fn, ok := b.u.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg() == b.u.pkg || fn.Signature().Recv() != nil || !advicePackage(fn.Pkg().Path()) {
		return fmt.Errorf("only proven read-only helpers are allowed")
	}
	owner, err := b.u.helperUnit(fn.Pkg().Path())
	if err != nil {
		return err
	}
	helper := owner.advice[owner.pkg.Scope().Lookup(fn.Name())]
	if helper == nil || helper.decl.Body == nil || index >= helper.sig.Params().Len() {
		return fmt.Errorf("cannot verify helper body")
	}
	param := helper.sig.Params().At(index)
	if !named(param.Type(), RuntimePath, "Point") {
		return fmt.Errorf("expected an explicit Point parameter")
	}
	// The imported signature and the rechecked source can have distinct
	// type parameters. Bind the caller's arguments to the source parameters.
	subst := b.helperSubstitution(id, fn, helper.sig, outer)
	if helper.wovenFor(subst) {
		return fmt.Errorf("cannot verify helper body")
	}
	nested := newPointBinder(owner, nil, &hook{})
	return nested.bind(helper.decl.Body, param, subst, true)
}
