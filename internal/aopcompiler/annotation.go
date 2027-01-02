package aopcompiler

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

type annotation struct {
	typ               types.Type
	registration      *listener
	pos               token.Pos
	value             *provider
	factory           *ast.Ident // local named function, called directly
	fields            string     // literal fields supplied by //hyperf:annotation
	dynamic, withMeta bool
	batch, exact      bool
	directive         bool
	required          bool
}

type listeners []listener

type listener struct {
	pkg   *types.Package
	typ   types.Type
	pos   token.Pos
	hooks []hook
}

// Require must be satisfied by this declaration, not an unrelated aspect
// that happens to apply to the same target.
type guard struct {
	pos         token.Pos
	annotations []*annotation
}

func annotationType(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	if _, ok := n.Underlying().(*types.Struct); !ok {
		return false
	}
	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(n), false, nil, "Process")
	fn, ok := obj.(*types.Func)
	return !ok || !pointAdvice(fn.Signature())
}

func (d *declaration) register(id *ast.Ident) error {
	typ := d.info.Instances[id].TypeArgs.At(0)
	if !annotationType(typ) {
		return d.errorf(id.Pos(), "OnAnnotation requires a named struct that is not an Aspect")
	}
	if l := d.listeners.find(typ); l != nil {
		return d.errorf(id.Pos(), "duplicate OnAnnotation for %s; first registered at %s", typ, d.at(l.pos))
	}
	// Only compiler inputs see these symbols. Include the qualified type
	// so two packages can both declare (for example) a Tag.
	key := sha256.Sum256([]byte(types.TypeString(types.Unalias(typ), nil)))
	name := types.Unalias(typ).(*types.Named).Obj().Name()
	for i := range d.hooks {
		bridge := fmt.Sprintf(bridgePrefix+"%s_%x_%d", name, key[:8], i)
		if obj := d.pkg.Scope().Lookup(bridge); obj != nil {
			return d.errorf(obj.Pos(), "%s conflicts with OnAnnotation at %s", bridge, d.at(id.Pos()))
		}
		d.hooks[i].bridge = bridge
	}
	d.listeners = append(d.listeners, listener{d.pkg, typ, id.Pos(), d.hooks})
	return nil
}

func (ls listeners) find(typ types.Type) *listener {
	for i := range ls {
		if types.Identical(ls[i].typ, typ) {
			return &ls[i]
		}
	}
	return nil
}

// Registrations are visible through one import edge, including blank
// imports. Never re-export a listener discovered in another package.
func (u *unit) visibleListeners() (listeners, error) {
	visible := slices.Clone(u.listeners)
	for _, pkg := range u.pkg.Imports() {
		owner := u.deps.source[pkg.Path()]
		if owner == nil {
			continue
		}
		for _, l := range owner.listeners {
			if prev := visible.find(l.typ); prev != nil {
				return nil, u.errorf(l.pos, "duplicate OnAnnotation for %s; first registered at %s", l.typ, u.at(prev.pos))
			}
			visible = append(visible, l)
		}
	}
	return visible, nil
}

func (d *declaration) addAnnotation(arg *ast.Expr) error {
	a := &annotation{typ: d.info.TypeOf(*arg), pos: (*arg).Pos()}
	if d.isNilExpr(*arg) {
		return d.errorf(a.pos, "nil annotation provider")
	}
	if sig, ok := a.typ.Underlying().(*types.Signature); ok {
		a.withMeta = sig.Params().Len() == 1 && named(sig.Params().At(0).Type(), RuntimePath, "Meta")
		if sig.Results().Len() != 1 || sig.Params().Len() != 0 && !a.withMeta {
			return d.errorf(a.pos, "annotation provider must be func() A or func(aop.Meta) A")
		}
		a.dynamic = true
		a.typ = sig.Results().At(0).Type()
		// A declared function needs neither a nil check nor a package
		// variable. Hoisting it can introduce a cycle through its body.
		base, _ := unwrapInstantiation(*arg)
		if id, ok := base.(*ast.Ident); ok {
			if fn, ok := d.info.Uses[id].(*types.Func); ok && fn.Pkg() == d.pkg {
				a.factory = id
			}
		}
	}
	if !annotationType(a.typ) {
		return d.errorf(a.pos, "WithAnnotation requires a named struct that is not an Aspect")
	}
	if a.factory == nil {
		a.value = d.hoist(arg, "annotation provider")
	}
	d.annotations = append(d.annotations, a)
	return nil
}

func (a *annotation) detail() string {
	return fmt.Sprintf("annotation %s", a.typ)
}

func (u *unit) expandTargets(decls []*target) error {
	visible, err := u.visibleListeners()
	if err != nil {
		return err
	}
	for _, t := range decls {
		for _, v := range t.variants() {
			if err := u.expand(v, visible); err != nil {
				return err
			}
		}
	}
	return nil
}

func (u *unit) expand(t *target, visible listeners) error {
	for _, g := range t.guards {
		if !slices.ContainsFunc(g.annotations, func(a *annotation) bool { return visible.find(a.typ) != nil }) {
			return u.errorf(g.pos, "Require needs an active aspect on %s; add WithAspect or register OnAnnotation", t.name())
		}
	}
	// Check conflicts before selecting winners. An explicit override must
	// never hide two conflicting batch rules.
	var values []*annotation
	for i, a := range t.annotations {
		keep := true
		for j, b := range t.annotations {
			if i == j || !types.Identical(a.typ, b.typ) {
				continue
			}
			switch {
			case a.exact == b.exact && a.batch == b.batch:
				if j < i {
					return u.errorf(a.pos, "duplicate annotation %s on %s; previous declaration at %s", a.typ, t.name(), u.at(b.pos))
				}
			case b.exact || a.batch:
				keep = false
			}
		}
		if keep {
			values = append(values, a)
		}
	}
	t.annotations = values
	for _, a := range values {
		if l := visible.find(a.typ); l != nil {
			a.registration = l
			for _, h := range l.hooks {
				h.ann = a
				h.pos = a.pos
				t.hooks = append(t.hooks, h)
			}
		}
	}
	return nil
}
