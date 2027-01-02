package aopcompiler

import (
	"go/token"
	"go/types"
	"slices"
)

func (d crossDecl) expandAlias(b *crossBundle, a *types.Alias) bool {
	obj := a.Obj()
	if obj.Pkg() == d.pkg {
		// Closure-local type declarations move with the closure.
		return obj.Parent() == d.pkg.Scope()
	}
	return b.aliasCycle(obj.Pkg())
}

// A facade may re-export a target type through several aliases. Importing
// it back into the target closes a cycle. Keep unrelated aliases intact:
// their underlying type may be private to the declaring package.
func (b *crossBundle) aliasCycle(pkg *types.Package) bool {
	if pkg == nil || pkg.Path() == b.targetPkg {
		return false
	}
	path := pkg.Path()
	cycle, seen := b.aliasCycles[path]
	if !seen {
		cycle = len(findImportCycle(b.targetPkg, path, b.graph)) > 0
		b.aliasCycles[path] = cycle
	}
	return cycle
}

// When removing aliases, preserve the name as well as the type of an
// embedded field. struct{User} and struct{Item} are distinct even when
// type User = Item. Adding a public User to the target changes its API.
func (d crossDecl) movedAlias(b *crossBundle, pos token.Pos, alias *types.Alias, embedded bool) (types.Type, error) {
	var err error
	preserve := func(name string, src, dst types.Type) types.Type {
		if err != nil {
			return dst
		}
		if t := d.embeddedType(b, name, src, dst); t != nil {
			err = d.checkMovedType(b, pos, t)
			return t
		}
		err = d.errorf(pos, "cannot preserve embedded field %s in %s: no equivalent type with this name", name, b.targetPkg)
		return dst
	}
	mapper := movedUnaliaser
	mapper.embedded = func(f *types.Var, dst types.Type) types.Type {
		return preserve(f.Name(), f.Type(), dst)
	}
	moved := mapper.apply(alias)
	if embedded {
		moved = preserve(alias.Obj().Name(), alias, moved)
	}
	return moved, err
}

func (d crossDecl) embeddedType(b *crossBundle, name string, src, dst types.Type) types.Type {
	elem := dst
	ptr, pointer := dst.(*types.Pointer)
	if pointer {
		elem = ptr.Elem()
	}
	if t, ok := elem.(*types.Named); ok && t.Obj().Name() == name {
		return dst
	}
	// An existing alias in the target can express the exact field.
	for _, pkg := range d.pkg.Imports() {
		if pkg.Path() != b.targetPkg {
			continue
		}
		obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		t := obj.Type()
		if a, ok := t.(*types.Alias); ok && a.TypeParams().Len() != 0 {
			base, ok := elem.(*types.Named)
			if !ok || base.TypeArgs().Len() != a.TypeParams().Len() {
				continue
			}
			var err error
			t, err = types.Instantiate(nil, a, slices.Collect(base.TypeArgs().Types()), true)
			if err != nil {
				continue
			}
		}
		if types.Identical(t, dst) {
			return t
		}
		if pointer && types.Identical(t, elem) {
			return types.NewPointer(t)
		}
	}
	// Retain an imported alias when it already spells the field name.
	var star bool
	if p, ok := src.(*types.Pointer); ok {
		src, star = p.Elem(), true
	}
	for a, ok := src.(*types.Alias); ok; a, ok = a.Rhs().(*types.Alias) {
		if obj := a.Obj(); obj.Name() == name && obj.Pkg() != d.pkg && a.TypeArgs().Len() == 0 && !b.aliasCycle(obj.Pkg()) {
			if star {
				return types.NewPointer(a)
			}
			return a
		}
	}
	return nil
}
