package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strings"
)

type selection struct {
	target    *target
	patterns  []string
	excluded  []string
	ambiguous token.Pos // defer the diagnostic until after Exclude
}

// Match each name component separately: a star must never cross the dot
// between a receiver and a method, or match methods in a function-only rule.
func (u *unit) match(call *ast.CallExpr, declarations []*target) ([]selection, error) {
	if len(call.Args) == 0 || call.Ellipsis.IsValid() {
		return nil, u.errorf(call.Pos(), "Match needs at least one pattern, supplied directly")
	}
	hits := make(map[*target]selection)
	for _, arg := range call.Args {
		value := u.info.Types[arg].Value
		if value == nil {
			return nil, u.errorf(arg.Pos(), "Match needs a constant string pattern")
		}
		raw := constant.StringVal(value)
		recv, method, qualified := strings.Cut(raw, ".")
		if !validPattern(recv) || qualified && !validPattern(method) {
			return nil, u.errorf(arg.Pos(), "invalid pattern %q: expected function or Type.method with optional *", raw)
		}
		count := 0
		for _, t := range declarations {
			if qualified != (t.sig.Recv() != nil) {
				continue
			}
			name := t.decl.Name.Name
			if name == "_" || !qualified && name == "init" {
				continue
			}
			if qualified {
				if !matchesName(recv, receiverName(t.sig.Recv())) || !matchesName(method, name) {
					continue
				}
			} else if !matchesName(recv, name) {
				continue
			}
			hit := hits[t]
			if hit.target == nil && qualified {
				switch u.processAspect(t) {
				case isAspect:
					continue
				case unknownAspect:
					hit.ambiguous = arg.Pos()
				}
			}
			hit.target = t
			hit.patterns = append(hit.patterns, raw)
			hits[t] = hit
			count++
		}
		if count == 0 {
			return nil, u.errorf(arg.Pos(), "no targets for pattern %q in %s", raw, u.pkg.Path())
		}
	}
	var result []selection
	for _, t := range declarations {
		if hit, ok := hits[t]; ok {
			result = append(result, hit)
		}
	}
	return result, nil
}

func validPattern(part string) bool {
	return part != "_" && token.IsIdentifier(strings.ReplaceAll(part, "*", "_"))
}

func matchesName(pattern, name string) bool {
	ok, _ := path.Match(pattern, name) // validPattern excludes all other glob syntax.
	return ok
}

func receiverName(recv *types.Var) string {
	t := types.Unalias(recv.Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	if recv, ok := t.(*types.Named); ok {
		return recv.Obj().Name()
	}
	return fmt.Sprint(t)
}

func (u *unit) selectTargets(expr ast.Expr, used map[*ast.Ident]bool, all []*target) ([]selection, bool, error) {
	arg := ast.Unparen(expr)
	if base, inPkg, excludes, ok, err := u.parseMatcherChain(arg, used); err != nil {
		return nil, false, err
	} else if ok {
		if inPkg != "" && inPkg != u.pkg.Path() {
			return nil, true, nil
		}
		selected, err := u.match(base, all)
		if err != nil {
			return nil, false, err
		}
		for _, exc := range excludes {
			var subset []*target
			for _, s := range selected {
				subset = append(subset, s.target)
			}
			excluded, err := u.match(exc, subset)
			if err != nil {
				return nil, false, err
			}
			skip := map[*target]bool{}
			var names []string
			for _, s := range excluded {
				skip[s.target] = true
				names = append(names, s.target.name())
			}
			keep := selected[:0]
			for _, s := range selected {
				if !skip[s.target] {
					s.excluded = append(s.excluded, names...)
					keep = append(keep, s)
				}
			}
			if len(keep) == 0 {
				return nil, false, u.errorf(exc.Pos(), "Exclude removes all targets")
			}
			selected = keep
		}
		return selected, false, nil
	}
	t, cross, err := u.directTarget(arg)
	if err != nil || cross {
		return nil, cross, err
	}
	return []selection{{target: t}}, false, nil
}

// parseMatcherChain unwraps Match / In / Exclude calls in any order.
func (u *unit) parseMatcherChain(expr ast.Expr, used map[*ast.Ident]bool) (matchCall *ast.CallExpr, inPkg string, excludes []*ast.CallExpr, ok bool, err error) {
	cur := ast.Unparen(expr)
	var hasIn bool
	for {
		call, isCall := cur.(*ast.CallExpr)
		if !isCall {
			if hasIn || len(excludes) > 0 {
				return nil, "", nil, false, u.errorf(expr.Pos(), "In and Exclude require Match")
			}
			return nil, "", nil, false, nil
		}
		id := callee(call.Fun)
		kind := u.marker(id)
		switch kind {
		case "Match":
			used[id] = true
			slices.Reverse(excludes)
			return call, inPkg, excludes, true, nil
		case "In":
			sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr)
			if !isSel {
				return nil, "", nil, false, u.errorf(call.Pos(), "In requires Match")
			}
			if hasIn {
				return nil, "", nil, false, u.errorf(id.Pos(), "use at most one In per Match chain")
			}
			if len(call.Args) != 1 || call.Ellipsis.IsValid() {
				return nil, "", nil, false, u.errorf(id.Pos(), "In requires a single constant package path")
			}
			val := u.info.Types[call.Args[0]].Value
			if val == nil || val.Kind() != constant.String {
				return nil, "", nil, false, u.errorf(call.Args[0].Pos(), "In requires a constant string package path")
			}
			inPkg = constant.StringVal(val)
			if inPkg == "" {
				return nil, "", nil, false, u.errorf(call.Args[0].Pos(), "In requires a non-empty constant string package path")
			}
			hasIn = true
			used[id] = true
			cur = ast.Unparen(sel.X)
		case "Exclude":
			sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr)
			if !isSel {
				return nil, "", nil, false, u.errorf(call.Pos(), "Exclude requires Match")
			}
			used[id] = true
			excludes = append(excludes, call)
			cur = ast.Unparen(sel.X)
		default:
			if hasIn || len(excludes) > 0 {
				return nil, "", nil, false, u.errorf(expr.Pos(), "In and Exclude require Match")
			}
			return nil, "", nil, false, nil
		}
	}
}

func (u *unit) checkTargetSelection(expr ast.Expr, fn *types.Func) error {
	base, _ := unwrapInstantiation(expr)
	selector, ok := base.(*ast.SelectorExpr)
	if !ok || u.info.Selections[selector] == nil {
		return nil
	}
	sel := u.info.Selections[selector]
	if types.IsInterface(sel.Recv()) {
		return u.errorf(expr.Pos(), "Weave target must be a concrete function, method expression, or Match(...)")
	}
	if len(sel.Index()) != 1 {
		return u.promotedMethodError(expr.Pos(), fn)
	}
	if sel.Kind() != types.MethodExpr {
		return u.errorf(expr.Pos(), "use a method expression such as (*Service).Run instead of a method value")
	}
	if fn.Name() == "Process" && pointAdvice(fn.Signature()) {
		return u.errorf(expr.Pos(), "unsupported target Aspect.Process")
	}
	return nil
}

func (u *unit) promotedMethodError(pos token.Pos, fn *types.Func) error {
	recv := fn.Signature().Recv()
	if recv == nil {
		return u.errorf(pos, "promoted method %s: select its declaring receiver", fn.Name())
	}
	rt := recv.Type()
	qualifier := func(p *types.Package) string {
		if p == u.pkg {
			return ""
		}
		return p.Name()
	}
	if types.IsInterface(rt) {
		return u.errorf(pos, "promoted method %s: select its declaring receiver (embedded interface %s cannot be woven)", fn.Name(), types.TypeString(rt, qualifier))
	}
	expr := types.TypeString(rt, qualifier)
	if strings.HasPrefix(expr, "*") {
		expr = "(" + expr + ")"
	}
	pkg := fn.Pkg()
	foreign := pkg != nil && pkg != u.pkg
	if foreign && u.deps != nil {
		if p := u.deps.listed[pkg.Path()]; p != nil && p.Standard {
			return u.errorf(pos, "promoted method %s: %s.%s belongs to the Go standard library and cannot be woven", fn.Name(), expr, fn.Name())
		}
	}
	name := receiverName(recv)
	unexported := false
	_ = walkType(rt, func(cur types.Type) error {
		if named, ok := cur.(interface{ Obj() *types.TypeName }); ok {
			if p := named.Obj().Pkg(); p != nil && p != u.pkg && !named.Obj().Exported() {
				unexported = true
			}
		}
		return nil
	})
	if unexported || hasFreeParameter(rt) {
		pattern := fmt.Sprintf("aop.Match(%q)", name+"."+fn.Name())
		if foreign {
			pattern += fmt.Sprintf(".In(%q)", pkg.Path())
		}
		return u.errorf(pos, "promoted method %s: select its declaring receiver via %s", fn.Name(), pattern)
	}
	return u.errorf(pos, "promoted method %s: select its declaring receiver %s.%s", fn.Name(), expr, fn.Name())
}

// Keep the declaration signature even for exact instances. Instantiating T
// with error or context.Context must not change a parameter or result's role.
func (u *unit) directTarget(arg ast.Expr) (*target, bool, error) {
	id := callee(arg)
	fn, _ := u.info.Uses[id].(*types.Func)
	if fn == nil {
		return nil, false, u.errorf(arg.Pos(), "Weave target must be a concrete function, method expression, or Match(...)")
	}
	if err := u.checkTargetSelection(arg, fn); err != nil {
		return nil, false, err
	}
	if fn.Pkg() != nil && fn.Pkg() != u.pkg {
		return nil, true, nil
	}
	t := u.advice[fn.Origin()]
	if t == nil {
		return nil, false, u.errorf(arg.Pos(), "Weave target must be a concrete function, method expression, or Match(...)")
	}
	base, _ := unwrapInstantiation(arg)
	if selector, ok := base.(*ast.SelectorExpr); ok && u.info.Selections[selector] != nil {
		sig := fn.Signature()
		args := receiverArgs(sig)
		if inst, ok := u.info.Instances[id]; ok {
			// Instantiate the declared method, not the selection: (*S).M
			// may refer to a value receiver S, which is what Point sees.
			methodArgs := slices.Collect(inst.TypeArgs.Types())
			typ, _ := types.Instantiate(nil, sig, methodArgs, false)
			sig = typ.(*types.Signature)
			args = append(args, methodArgs...)
		}
		if len(args) > 0 {
			t = t.instance(sig, args)
		}
	} else if inst, ok := u.info.Instances[id]; ok {
		t = t.instance(inst.Type.(*types.Signature), slices.Collect(inst.TypeArgs.Types()))
	}
	return t, false, nil
}

func receiverArgs(sig *types.Signature) []types.Type {
	typ := types.Unalias(sig.Recv().Type())
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = types.Unalias(ptr.Elem())
	}
	if n, ok := typ.(*types.Named); ok {
		return slices.Collect(n.TypeArgs().Types())
	}
	return nil
}

func (t *target) instance(sig *types.Signature, args []types.Type) *target {
	for _, inst := range t.instances {
		if slices.EqualFunc(inst.typeArgs, args, types.Identical) {
			return inst
		}
	}
	inst := &target{file: t.file, decl: t.decl, original: t.sig, sig: sig, typeArgs: args}
	t.instances = append(t.instances, inst)
	return inst
}
