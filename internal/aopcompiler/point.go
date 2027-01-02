package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
)

// Inputs have a name and a parameter index. Outputs only have a result index.
type slot struct {
	name        string
	index       int
	read, write bool
}

// Follow the actual parameter object, local aliases, immediate closures, and
// same-package static helpers. Synchronous opaque calls or non-constant keys
// automatically fall back to dynamic full-slot binding for this layer only.
// When t is nil, only target-independent Point rules are checked (e.g. standalone listeners).
func (u *unit) bindPoint(t *target, h *hook, body *ast.BlockStmt, point *types.Var, subst substitution) error {
	b := newPointBinder(u, t, h)
	return b.bind(body, point, subst, false)
}

func newPointBinder(u *unit, t *target, h *hook) *pointBinder {
	return &pointBinder{
		u:          u,
		target:     t,
		hook:       h,
		visited:    make(map[visitKey]bool),
		genVisited: make(map[visitKey][]substitution),
		genActive:  make(map[visitKey]int),
	}
}

type visitKey struct {
	fn      *types.Func
	param   *types.Var
	inDefer bool
}

type pointBinder struct {
	u          *unit
	target     *target
	hook       *hook
	visited    map[visitKey]bool
	genVisited map[visitKey][]substitution
	genActive  map[visitKey]int
}

func (b *pointBinder) bind(body *ast.BlockStmt, point *types.Var, subst substitution, inDefer bool) error {
	tracked := map[*types.Var]bool{point: true}
	queue := []*types.Var{point}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		var err error
		ast.PreorderStack(body, nil, func(n ast.Node, stack []ast.Node) bool {
			if err != nil {
				return false
			}
			id, ok := n.(*ast.Ident)
			if !ok || b.u.info.Uses[id] != cur {
				return true
			}
			alias, e := b.pointUse(body, id, stack, subst, inDefer)
			if e != nil {
				err = b.u.errorf(id.Pos(), "%v", e)
				return false
			}
			if alias != nil && !tracked[alias] {
				tracked[alias] = true
				queue = append(queue, alias)
			}
			return true
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *pointBinder) pointUse(body *ast.BlockStmt, id *ast.Ident, stack []ast.Node, subst substitution, inDefer bool) (*types.Var, error) {
	parent, outer := enclosing(stack)
	if sel, ok := parent.(*ast.SelectorExpr); ok && ast.Unparen(sel.X) == id {
		op := sel.Sel.Name
		if err := b.checkLifetime(stack, directCall(sel, outer), op, inDefer, subst); err != nil {
			return nil, err
		}
		if b.target != nil && op == "ProceedContext" {
			b.hook.proceedContext = true
		}
		return nil, nil
	}
	if alias, handled, err := b.localAlias(body, id, parent, stack, subst); handled {
		return alias, err
	}
	call, ok := parent.(*ast.CallExpr)
	if !ok || !b.u.info.Types[call.Fun].IsValue() {
		return nil, fmt.Errorf("use Point directly in an aop accessor, Meta, Proceed, ProceedContext or a synchronous call")
	}
	argIdx := exprIndex(call.Args, id)
	if argIdx < 0 {
		return nil, fmt.Errorf("use Point directly in an aop accessor, Meta, Proceed, ProceedContext or a synchronous call")
	}
	fn := callee(call.Fun)
	obj, isFunc := b.u.info.Uses[fn].(*types.Func)
	typeArgs := b.u.info.Instances[fn].TypeArgs
	if isFunc && obj.Pkg() != nil {
		path := obj.Pkg().Path()
		if argIdx != 0 && path == RuntimePath {
			// Only the first argument is the handle. Storing another Point in
			// a business slot would publish it even when the slot type is any.
			switch obj.Name() {
			case "SetValue", "SetArg", "SetResult":
				return nil, fmt.Errorf("cannot store Point as a value in %s", obj.Name())
			}
		}
		if argIdx == 0 && path == RuntimePath && typeArgs.Len() == 1 {
			return nil, b.accessorUse(call, stack, obj.Name(), typeArgs.At(0), subst, inDefer)
		}
		if recv := obj.Signature().Recv(); argIdx == 0 && recv != nil && named(recv.Type(), RuntimePath, "Point") {
			op := obj.Name()
			if err := b.checkLifetime(stack, call, op, inDefer, subst); err != nil {
				return nil, err
			}
			if b.target != nil && op == "ProceedContext" {
				b.hook.proceedContext = true
			}
			return nil, nil
		}
	}
	return b.bindCall(body, call, argIdx, stack, subst, inDefer)
}

func (b *pointBinder) localAlias(body *ast.BlockStmt, id *ast.Ident, parent ast.Node, stack []ast.Node, subst substitution) (*types.Var, bool, error) {
	var lhs ast.Expr
	switch stmt := parent.(type) {
	case *ast.AssignStmt:
		if stmt.Tok != token.DEFINE && stmt.Tok != token.ASSIGN {
			return nil, false, nil
		}
		if exprIndex(stmt.Lhs, id) >= 0 {
			_, err := b.callContext(stack, nil, subst)
			return nil, true, err
		}
		idx := exprIndex(stmt.Rhs, id)
		if idx < 0 || idx >= len(stmt.Lhs) {
			return nil, false, nil
		}
		lhs = ast.Unparen(stmt.Lhs[idx])
	case *ast.ValueSpec:
		idx := exprIndex(stmt.Values, id)
		if idx < 0 || idx >= len(stmt.Names) {
			return nil, false, nil
		}
		lhs = stmt.Names[idx]
	default:
		return nil, false, nil
	}
	if _, err := b.callContext(stack, nil, subst); err != nil {
		return nil, true, err
	}
	target, ok := lhs.(*ast.Ident)
	if !ok {
		return nil, true, fmt.Errorf("cannot store Point outside a local variable")
	}
	if target.Name == "_" {
		return nil, true, nil
	}
	v, ok := b.u.info.ObjectOf(target).(*types.Var)
	// A literal's named results are inside body, but a bare return publishes them.
	if !ok || v.IsField() || v.Kind() == types.ResultVar || v.Pos() < body.Pos() || v.Pos() > body.End() {
		return nil, true, fmt.Errorf("cannot store Point outside a local variable")
	}
	if !named(subst.apply(v.Type()), RuntimePath, "Point") {
		return nil, true, fmt.Errorf("cannot assign Point to %s", v.Type())
	}
	return v, true, nil
}

func (b *pointBinder) accessorUse(call *ast.CallExpr, stack []ast.Node, op string, rawType types.Type, subst substitution, inDefer bool) error {
	if err := b.checkLifetime(stack, call, op, inDefer, subst); err != nil {
		return err
	}
	typ := subst.apply(rawType)
	t, h := b.target, b.hook
	var s slot
	switch op {
	case "Annotation":
		if !annotationType(typ) {
			return fmt.Errorf("Annotation requires a named struct that does not implement Aspect, got %s", typ)
		}
		if t == nil {
			return nil
		}
		for _, a := range t.annotations {
			if types.Identical(a.typ, typ) && !slices.Contains(h.reads, a) {
				h.reads = append(h.reads, a)
			}
		}
		return nil
	case "Receiver":
		if t == nil {
			return nil
		}
		if err := checkReceiver(t.sig.Recv(), typ); err != nil {
			return err
		}
		h.receivers = appendType(h.receivers, typ)
		return nil
	case "Arg", "SetArg":
		key := b.u.info.Types[call.Args[1]].Value
		if key == nil {
			h.markDynamic(op + " variable name")
			return nil
		}
		s.name = constant.StringVal(key)
		if s.name == "" || s.name == "_" {
			return fmt.Errorf("missing parameter %q; use a non-blank target parameter name", s.name)
		}
		if t == nil {
			return nil
		}
		s.index = input(t.sig, s.name)
		if s.index < 0 {
			return fmt.Errorf("missing parameter %q; use a non-blank target parameter name", s.name)
		}
		if actual := t.sig.Params().At(s.index).Type(); !types.Identical(actual, typ) {
			return fmt.Errorf("parameter %q has type %s, got %s; %s", s.name, actual, typ, b.u.typeSuggestion(call, op, actual))
		}
		if op == "SetArg" && s.index == 0 && hasContext(t.original) {
			h.setContext = true
		}
	case "Result", "SetResult", "SetValue":
		count := -1
		if t != nil {
			count = businessResults(t.original)
		}
		index, dynamic, err := b.u.resultIndex(call, op, count)
		if err != nil {
			return err
		}
		if dynamic {
			h.markDynamic(op + " variable index")
			return nil
		}
		if t == nil {
			return nil
		}
		s.index = index
		if actual := t.sig.Results().At(index).Type(); !types.Identical(actual, typ) {
			return fmt.Errorf("result %d has type %s, got %s; %s", index, actual, typ, b.u.typeSuggestion(call, op, actual))
		}
	default:
		return fmt.Errorf("unsupported Point access %s", op)
	}
	i := slices.IndexFunc(h.slots, func(prev slot) bool {
		return s.name == prev.name && s.index == prev.index
	})
	if i < 0 {
		i = len(h.slots)
		h.slots = append(h.slots, s)
	}
	if op == "Arg" || op == "Result" {
		h.slots[i].read = true
	} else {
		h.slots[i].write = true
	}
	return nil
}

func (b *pointBinder) bindCall(body *ast.BlockStmt, call *ast.CallExpr, argIdx int, stack []ast.Node, subst substitution, inDefer bool) (*types.Var, error) {
	deferred, err := b.callContext(stack, call, subst)
	if err != nil {
		return nil, err
	}
	deferNow := inDefer || deferred
	callback := b.u.localCallback(body, call.Fun)
	if callback != nil {
		// A function value still uses dynamic slots. Check the known body
		// independently so a later direct call can infer its own bindings.
		b.hook.markDynamic(types.ExprString(call.Fun))
		if b.target != nil {
			b = newPointBinder(b.u, nil, &hook{})
		}
		resolved := *call
		resolved.Fun = callback
		call = &resolved
	}
	if lit, ok := ast.Unparen(call.Fun).(*ast.FuncLit); ok {
		sig, _ := b.u.info.TypeOf(lit).(*types.Signature)
		if sig != nil && (!sig.Variadic() || argIdx < sig.Params().Len()-1) && argIdx < sig.Params().Len() {
			param := sig.Params().At(argIdx)
			if named(subst.apply(param.Type()), RuntimePath, "Point") {
				if param.Name() == "" || param.Name() == "_" {
					return nil, nil
				}
				if callback == nil {
					// An immediate literal can assign to enclosing locals.
					// Track its parameter in the same queue so references on
					// either side retain their full lexical go/defer context.
					return param, nil
				}
				return nil, b.bind(lit.Body, param, subst, deferNow)
			}
		}
		if deferNow {
			return nil, fmt.Errorf("cannot defer an unverified Point argument to a function literal")
		}
		b.hook.markDynamic("func literal")
		return nil, nil
	}
	return nil, b.helperCall(call, argIdx, subst, deferNow)
}

func (b *pointBinder) helperCall(call *ast.CallExpr, argIdx int, subst substitution, deferNow bool) error {
	fnIdent := callee(call.Fun)
	if fnObj, ok := b.u.info.Uses[fnIdent].(*types.Func); ok && fnObj.Pkg() == b.u.pkg {
		origin := fnObj.Origin()
		if helper := b.u.advice[origin]; helper != nil && helper.decl.Body != nil {
			paramIdx := b.u.paramIndex(call, argIdx)
			sig := origin.Signature()
			helperSubst := b.helperSubstitution(fnIdent, fnObj, sig, subst)
			// The wrapper can expose the handle to another aspect before the
			// original body runs. Dynamic slots cannot prove its lifetime.
			if helper.wovenFor(helperSubst) {
				if deferNow {
					return fmt.Errorf("cannot defer %s with Point: woven helper", types.ExprString(call.Fun))
				}
				return fmt.Errorf("cannot pass Point to woven helper %s", types.ExprString(call.Fun))
			}
			if paramIdx >= 0 && paramIdx < sig.Params().Len() && (!sig.Variadic() || paramIdx < sig.Params().Len()-1) {
				param := sig.Params().At(paramIdx)
				if named(helperSubst.apply(param.Type()), RuntimePath, "Point") {
					if param.Name() == "" || param.Name() == "_" {
						return nil
					}
					key := visitKey{fn: origin, param: param, inDefer: deferNow}
					if len(helperSubst) == 0 {
						if b.visited[key] {
							return nil
						}
						b.visited[key] = true
						return b.bind(helper.decl.Body, param, nil, deferNow)
					}
					if slices.ContainsFunc(b.genVisited[key], func(prev substitution) bool {
						return equalSubstitution(prev, helperSubst)
					}) {
						return nil
					}
					if b.genActive[key] > 0 {
						// Polymorphic recursion with changing type arguments: fall back cleanly
						// so we terminate without silently dropping new slot/annotation bindings.
						if deferNow {
							return fmt.Errorf("cannot defer an unverified recursive call with Point")
						}
						b.hook.markDynamic(types.ExprString(call.Fun))
						return nil
					}
					b.genVisited[key] = append(b.genVisited[key], helperSubst)
					b.genActive[key]++
					defer func() { b.genActive[key]-- }()
					return b.bind(helper.decl.Body, param, helperSubst, deferNow)
				}
			}
		}
	}
	if deferNow {
		if err := b.checkDeferredHelper(call, argIdx, subst); err != nil {
			return fmt.Errorf("cannot defer %s with Point: %w", types.ExprString(call.Fun), err)
		}
	}
	b.hook.markDynamic(types.ExprString(call.Fun))
	return nil
}

func equalSubstitution(a, b substitution) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !types.Identical(va, vb) {
			return false
		}
	}
	return true
}

func (b *pointBinder) helperSubstitution(fnIdent *ast.Ident, fnObj *types.Func, origSig *types.Signature, outer substitution) substitution {
	var out substitution
	bind := func(params *types.TypeParamList, args *types.TypeList) {
		if params == nil || args == nil || params.Len() != args.Len() {
			return
		}
		if out == nil {
			out = make(substitution, params.Len())
		}
		for i := range params.Len() {
			out[params.At(i)] = outer.apply(args.At(i))
		}
	}
	if origSig.RecvTypeParams().Len() > 0 && fnObj.Signature().Recv() != nil {
		recvType := types.Unalias(fnObj.Signature().Recv().Type())
		if ptr, ok := recvType.(*types.Pointer); ok {
			recvType = types.Unalias(ptr.Elem())
		}
		if n, ok := recvType.(*types.Named); ok {
			bind(origSig.RecvTypeParams(), n.TypeArgs())
		}
	}
	if origSig.TypeParams().Len() > 0 {
		bind(origSig.TypeParams(), b.u.info.Instances[fnIdent].TypeArgs)
	}
	return out
}

func exprIndex(list []ast.Expr, target ast.Expr) int {
	for i, expr := range list {
		if ast.Unparen(expr) == target {
			return i
		}
	}
	return -1
}

func appendType(list []types.Type, typ types.Type) []types.Type {
	if slices.ContainsFunc(list, func(prev types.Type) bool { return types.Identical(prev, typ) }) {
		return list
	}
	return append(list, typ)
}

func (u *unit) resultIndex(call *ast.CallExpr, op string, count int) (int, bool, error) {
	// Result has an optional index. SetResult uses the same position but
	// requires the index, while SetValue always addresses the first slot.
	if op == "Result" && (call.Ellipsis.IsValid() || len(call.Args) > 2) {
		return 0, false, fmt.Errorf("%s accepts at most one result index, without slice expansion", op)
	}
	var index int64
	if op == "SetResult" || (op == "Result" && len(call.Args) > 1) {
		key := u.info.Types[call.Args[1]].Value
		if key == nil {
			return 0, true, nil
		}
		index, _ = constant.Int64Val(constant.ToInt(key)) // already type-checked as int
	}
	if index < 0 {
		return 0, false, fmt.Errorf("business result %d is out of range; use a non-negative index", index)
	}
	if count < 0 {
		return int(index), false, nil
	}
	if count == 0 {
		return 0, false, fmt.Errorf("%s requires a business result; a trailing error is returned by Proceed", op)
	}
	if index >= int64(count) {
		return 0, false, fmt.Errorf("business result %d is out of range; use an index from 0 through %d", index, count-1)
	}
	return int(index), false, nil
}

// Follow only the calls that actually use or capture Point. Arguments of
// go and defer statements are evaluated synchronously at the call site.
func (b *pointBinder) callContext(stack []ast.Node, call *ast.CallExpr, subst substitution) (inDefer bool, err error) {
	for i, n := range slices.Backward(stack) {
		switch x := n.(type) {
		case *ast.FuncLit:
			if c := directCall(x, stack[:i]); c != nil {
				call = c
				continue
			}
			parent, _ := enclosing(stack[:i])
			if c, ok := parent.(*ast.CallExpr); ok && b.synchronousCallback(c, x, subst) {
				call = c
				continue
			}
			return false, fmt.Errorf("a closure capturing Point requires a direct synchronous call or defer")
		case *ast.GoStmt:
			if x.Call == call {
				return false, fmt.Errorf("Point access must be synchronous")
			}
		case *ast.DeferStmt:
			if x.Call == call {
				inDefer = true
			}
		}
	}
	return inDefer, nil
}

func (b *pointBinder) checkLifetime(stack []ast.Node, call *ast.CallExpr, op string, inDefer bool, subst substitution) error {
	if call == nil {
		return fmt.Errorf("Point.%s requires a direct synchronous call", op)
	}
	deferred, err := b.callContext(stack, call, subst)
	if err != nil {
		return err
	}
	if (inDefer || deferred) && op != "Meta" && op != "Arg" && op != "Result" && op != "Receiver" && op != "Annotation" {
		return fmt.Errorf("cannot defer %s; only Point reads are allowed in deferred code", op)
	}
	return nil
}

// Ignore parentheses around an expression while retaining the outer stack.
func enclosing(stack []ast.Node) (ast.Node, []ast.Node) {
	for i, s := range slices.Backward(stack) {
		if _, paren := s.(*ast.ParenExpr); !paren {
			return s, stack[:i]
		}
	}
	return nil, nil
}

func directCall(expr ast.Expr, stack []ast.Node) *ast.CallExpr {
	parent, _ := enclosing(stack)
	if call, ok := parent.(*ast.CallExpr); ok && ast.Unparen(call.Fun) == expr {
		return call
	}
	return nil
}

func checkReceiver(recv *types.Var, typ types.Type) error {
	if recv == nil {
		return fmt.Errorf("target has no receiver")
	}
	if iface, ok := typ.Underlying().(*types.Interface); ok && types.Implements(recv.Type(), iface) {
		return nil
	}
	if !types.Identical(typ, recv.Type()) {
		return fmt.Errorf("receiver has type %s, got %s", recv.Type(), typ)
	}
	return nil
}

// unwrapInstantiation strips parentheses and an optional generic
// instantiation (f[T] or f[T1, T2]) so callers can inspect the underlying symbol.
func unwrapInstantiation(expr ast.Expr) (ast.Expr, bool) {
	expr = ast.Unparen(expr)
	switch x := expr.(type) {
	case *ast.IndexExpr:
		return ast.Unparen(x.X), true
	case *ast.IndexListExpr:
		return ast.Unparen(x.X), true
	}
	return expr, false
}

// Both explicit and inferred type arguments are recorded on the function
// identifier, independently of the import alias.
func callee(expr ast.Expr) *ast.Ident {
	expr, _ = unwrapInstantiation(expr)
	if selector, ok := expr.(*ast.SelectorExpr); ok {
		return selector.Sel
	}
	id, _ := expr.(*ast.Ident)
	return id
}
