package aopcompiler

import "go/types"

// Accessor types are expressions inside a generic body, not generic
// declarations themselves. Rebuild unnamed composites and let go/types
// instantiate named types without descending into recursive definitions.
type substitution map[*types.TypeParam]types.Type

func (s substitution) apply(typ types.Type) types.Type {
	if len(s) == 0 {
		return typ
	}
	return typeMapper{params: s}.apply(typ)
}

type typeMapper struct {
	params substitution
	// When reconciling independently checked packages, resolve aliases
	// before mapping each named origin and instantiating its arguments.
	origin func(*types.Named) *types.Named
	// Rewriting an embedded alias must preserve its field name.
	embedded func(*types.Var, types.Type) types.Type
}

func (s typeMapper) apply(typ types.Type) types.Type {
	switch t := typ.(type) {
	case *types.TypeParam:
		if arg, ok := s.params[t]; ok {
			return arg
		}
	case *types.Named:
		origin := t.Origin()
		if s.origin != nil {
			origin = s.origin(origin)
		}
		if t.TypeArgs().Len() > 0 {
			return s.instantiate(origin, t.TypeArgs())
		}
		return origin
	case *types.Alias:
		// Local aliases may refer to parameters of the enclosing function.
		if obj := t.Obj(); s.origin != nil || obj.Pkg() != nil && obj.Parent() != obj.Pkg().Scope() {
			return s.apply(types.Unalias(t))
		}
		if t.TypeArgs().Len() > 0 {
			return s.instantiate(t.Origin(), t.TypeArgs())
		}
	case *types.Union:
		var terms []*types.Term
		for term := range t.Terms() {
			terms = append(terms, types.NewTerm(term.Tilde(), s.apply(term.Type())))
		}
		return types.NewUnion(terms)
	case *types.Pointer:
		return types.NewPointer(s.apply(t.Elem()))
	case *types.Array:
		return types.NewArray(s.apply(t.Elem()), t.Len())
	case *types.Slice:
		return types.NewSlice(s.apply(t.Elem()))
	case *types.Map:
		return types.NewMap(s.apply(t.Key()), s.apply(t.Elem()))
	case *types.Chan:
		return types.NewChan(t.Dir(), s.apply(t.Elem()))
	case *types.Signature:
		return types.NewSignatureType(nil, nil, nil, s.tuple(t.Params()), s.tuple(t.Results()), t.Variadic())
	case *types.Struct:
		var fields []*types.Var
		var tags []string
		for i := range t.NumFields() {
			f := t.Field(i)
			typ := s.apply(f.Type())
			if f.Embedded() && s.embedded != nil {
				typ = s.embedded(f, typ)
			}
			fields = append(fields, types.NewField(f.Pos(), f.Pkg(), f.Name(), typ, f.Embedded()))
			tags = append(tags, t.Tag(i))
		}
		return types.NewStruct(fields, tags)
	case *types.Interface:
		var methods []*types.Func
		var embedded []types.Type
		for m := range t.ExplicitMethods() {
			methods = append(methods, types.NewFunc(m.Pos(), m.Pkg(), m.Name(), s.apply(m.Signature()).(*types.Signature)))
		}
		for e := range t.EmbeddedTypes() {
			embedded = append(embedded, s.apply(e))
		}
		iface := types.NewInterfaceType(methods, embedded)
		if t.IsImplicit() {
			iface.MarkImplicit()
		}
		return iface.Complete()
	}
	return typ
}

func (s typeMapper) tuple(t *types.Tuple) *types.Tuple {
	var vars []*types.Var
	for v := range t.Variables() {
		vars = append(vars, types.NewParam(v.Pos(), v.Pkg(), v.Name(), s.apply(v.Type())))
	}
	return types.NewTuple(vars...)
}

// The original program has already passed Go's arity and constraint checks.
func (s typeMapper) instantiate(origin types.Type, args *types.TypeList) types.Type {
	var list []types.Type
	for arg := range args.Types() {
		list = append(list, s.apply(arg))
	}
	instance, _ := types.Instantiate(nil, origin, list, false)
	return instance
}
