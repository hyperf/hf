package aopcompiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
)

var errorType = types.Universe.Lookup("error").Type()

func named(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}

func hasContext(s *types.Signature) bool {
	return s.Params().Len() > 0 && named(s.Params().At(0).Type(), "context", "Context")
}

func hasError(s *types.Signature) bool {
	n := s.Results().Len()
	return n > 0 && types.Identical(s.Results().At(n-1).Type(), errorType)
}

func businessResults(s *types.Signature) int {
	n := s.Results().Len()
	if hasError(s) {
		return n - 1
	}
	return n
}

// A method with its own type parameters cannot implement an interface.
func genericMethod(s *types.Signature) bool {
	return s.Recv() != nil && s.TypeParams().Len() > 0
}

func pointAdvice(s *types.Signature) bool {
	return !genericMethod(s) && s.Params().Len() == 2 && hasContext(s) &&
		named(s.Params().At(1).Type(), RuntimePath, "Point") &&
		s.Results().Len() == 1 && hasError(s)
}

type aspectMatch uint8

const (
	notAspect aspectMatch = iota
	isAspect
	unknownAspect
)

// Even a possible specialization must invalidate the consumer's cached build.
func (u *unit) potentialAspect(sig *types.Signature) bool {
	return u.matchAspect(sig) != notAspect
}

// Match applies to the whole declaration. Skip Process only if a
// specialization can implement Aspect.
func (u *unit) matchAspect(sig *types.Signature) aspectMatch {
	if pointAdvice(sig) {
		return isAspect
	}
	if genericMethod(sig) || sig.RecvTypeParams().Len()+sig.TypeParams().Len() == 0 {
		return notAspect
	}
	want := u.aspectSignature()
	if want == nil {
		return notAspect
	}
	return matchGenericAspect(sig, want)
}

func (u *unit) aspectSignature() *types.Signature {
	findImport := func(path string) *types.Package {
		for _, imp := range u.pkg.Imports() {
			if imp.Path() == path {
				return imp
			}
		}
		if u.deps != nil {
			if pkg, err := u.deps.Import(path); err == nil {
				return pkg
			}
		}
		return nil
	}
	if pkg := findImport(RuntimePath); pkg != nil {
		if aspect := pkg.Scope().Lookup("Aspect"); aspect != nil {
			obj, _, _ := types.LookupFieldOrMethod(aspect.Type(), false, nil, "Process")
			if fn, ok := obj.(*types.Func); ok && pointAdvice(fn.Signature()) {
				return fn.Signature()
			}
		}
	}
	// A package with annotation comments may not import aop directly.
	var ctxType types.Type
	if ctxPkg := findImport("context"); ctxPkg != nil {
		if obj, ok := ctxPkg.Scope().Lookup("Context").(*types.TypeName); ok {
			ctxType = obj.Type()
		}
	}
	return syntheticAspectSignature(ctxType)
}

func makeAspectSignature(ctxType, pointType types.Type) *types.Signature {
	params := types.NewTuple(
		types.NewVar(token.NoPos, nil, "", ctxType),
		types.NewVar(token.NoPos, nil, "", pointType),
	)
	results := types.NewTuple(types.NewVar(token.NoPos, nil, "", errorType))
	return types.NewSignatureType(nil, nil, nil, params, results, false)
}

func syntheticAspectSignature(ctxType types.Type) *types.Signature {
	if ctxType == nil {
		ctxPkg := types.NewPackage("context", "context")
		anyType := types.Universe.Lookup("any").Type()
		errSig := types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(token.NoPos, nil, "", errorType)), false)
		valSig := types.NewSignatureType(nil, nil, nil,
			types.NewTuple(types.NewVar(token.NoPos, nil, "", anyType)),
			types.NewTuple(types.NewVar(token.NoPos, nil, "", anyType)), false)
		doneSig := types.NewSignatureType(nil, nil, nil, nil,
			types.NewTuple(types.NewVar(token.NoPos, nil, "", types.NewChan(types.RecvOnly, types.NewStruct(nil, nil)))), false)
		iface := types.NewInterfaceType([]*types.Func{
			types.NewFunc(token.NoPos, ctxPkg, "Done", doneSig),
			types.NewFunc(token.NoPos, ctxPkg, "Err", errSig),
			types.NewFunc(token.NoPos, ctxPkg, "Value", valSig),
		}, nil)
		iface.Complete()
		ctxType = types.NewNamed(types.NewTypeName(token.NoPos, ctxPkg, "Context", nil), iface, nil)
	}
	rtPkg := types.NewPackage(RuntimePath, "aop")
	meta := types.NewNamed(types.NewTypeName(token.NoPos, rtPkg, "Meta", nil), types.NewStruct(nil, nil), nil)
	pt := types.NewNamed(types.NewTypeName(token.NoPos, rtPkg, "Point", nil), types.NewStruct(nil, nil), nil)
	recv := types.NewVar(token.NoPos, rtPkg, "", pt)
	pt.AddMethod(types.NewFunc(token.NoPos, rtPkg, "Meta",
		types.NewSignatureType(recv, nil, nil, nil, types.NewTuple(types.NewVar(token.NoPos, nil, "", meta)), false)))
	pt.AddMethod(types.NewFunc(token.NoPos, rtPkg, "Proceed",
		types.NewSignatureType(recv, nil, nil, nil, types.NewTuple(types.NewVar(token.NoPos, nil, "", errorType)), false)))
	pt.AddMethod(types.NewFunc(token.NoPos, rtPkg, "ProceedContext",
		types.NewSignatureType(recv, nil, nil,
			types.NewTuple(types.NewVar(token.NoPos, nil, "", ctxType)),
			types.NewTuple(types.NewVar(token.NoPos, nil, "", errorType)), false)))
	return makeAspectSignature(ctxType, pt)
}

func matchGenericAspect(sig, want *types.Signature) aspectMatch {
	s := make(substitution)
	if !s.bindSignature(sig, want) || !pointAdvice(s.apply(sig).(*types.Signature)) {
		return notAspect
	}
	result := isAspect
	for tp, arg := range s {
		c := s.apply(tp.Constraint()).Underlying().(*types.Interface)
		if types.Satisfies(arg, c) {
			continue
		}
		if !hasFreeParameter(c) {
			return notAspect
		}
		result = unknownAspect
	}
	return result
}

// Bind only direct parameters. Leave the complete signature and constraint
// checks to go/types instead of attempting general type inference.
func (s substitution) bindSignature(from, to *types.Signature) bool {
	return from.Variadic() == to.Variadic() &&
		s.bindTuple(from.Params(), to.Params()) && s.bindTuple(from.Results(), to.Results())
}

func (s substitution) bindTuple(from, to *types.Tuple) bool {
	if from.Len() != to.Len() {
		return false
	}
	for i := range from.Len() {
		tp, ok := types.Unalias(from.At(i).Type()).(*types.TypeParam)
		if !ok {
			continue
		}
		arg := to.At(i).Type()
		if prev := s[tp]; prev != nil {
			if !types.Identical(prev, arg) {
				return false
			}
			continue
		}
		// Record before recursing. Err() E on context.Context binds E to
		// error, whose Error() string may in turn bind another parameter.
		s[tp] = arg
		for m := range tp.Constraint().Underlying().(*types.Interface).Methods() {
			obj, _, _ := types.LookupFieldOrMethod(arg, false, m.Pkg(), m.Name())
			actual, ok := obj.(*types.Func)
			if !ok || !s.bindSignature(m.Signature(), actual.Signature()) {
				return false
			}
		}
	}
	return true
}

func hasFreeParameter(t types.Type) bool {
	found := false
	walkType(t, func(part types.Type) error {
		if _, ok := part.(*types.TypeParam); ok {
			found = true
		}
		return nil
	})
	return found
}

func input(sig *types.Signature, name string) int {
	if name != "" && name != "_" {
		for i := range sig.Params().Len() {
			if sig.Params().At(i).Name() == name {
				return i
			}
		}
	}
	return -1
}

func (u *unit) aspectBody(h *hook) (*unit, *ast.BlockStmt, error) {
	fn := h.fn.Origin()
	owner := u
	if fn.Pkg() != u.pkg {
		owner = u.deps.source[fn.Pkg().Path()]
	}
	if owner == nil || owner.advice[fn] == nil || owner.advice[fn].decl.Body == nil {
		return nil, nil, fmt.Errorf("cannot locate the Go body of %s", h.name)
	}

	advice := owner.advice[fn]
	if advice.woven() {
		return nil, nil, fmt.Errorf("cannot use woven function %s as an aspect", h.name)
	}

	return owner, advice.decl.Body, nil
}

func (u *unit) bindAdvice(t target, h *hook) error {
	// Instantiating T with context.Context or error must not change its role.
	if err := checkSignature(t.original, h.requireContext, h.requireError); err != nil {
		return err
	}
	return u.checkAspect(h, &t)
}

func (u *unit) checkAspect(h *hook, t *target) error {
	owner, body, err := u.aspectBody(h)
	if err != nil {
		return err
	}
	fn := h.fn.Origin()
	// go/types records Point references against the original declaration.
	// Specialize the types but keep the original parameter for lookup.
	sig := fn.Signature()
	params := sig.TypeParams()
	if sig.Recv() != nil {
		params = sig.RecvTypeParams()
	}
	if params.Len() != len(h.typeArgs) {
		return fmt.Errorf("instantiate generic aspect %s before weaving", h.name)
	}
	var subst substitution
	if params.Len() > 0 {
		subst = make(substitution, params.Len())
		for i, arg := range h.typeArgs {
			subst[params.At(i)] = arg
		}
	}
	if !pointAdvice(subst.apply(sig).(*types.Signature)) {
		return fmt.Errorf("expected func(context.Context, aop.Point) error, got %s", sig)
	}
	return owner.bindPoint(t, h, body, sig.Params().At(1), subst)
}
