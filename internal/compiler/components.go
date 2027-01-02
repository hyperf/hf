package compiler

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hyperf/hf/internal/aopcomments"
	"github.com/hyperf/hf/internal/aopcompiler"
	"golang.org/x/mod/module"
)

func belowModules(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && (rel == "modules" || strings.HasPrefix(filepath.ToSlash(rel), "modules/"))
}

// InModule reports whether this package is in the main module containing
// root. Workspace members can share both the filesystem and import prefix.
func (u SourcePackage) InModule(root string) bool {
	return u.Module != nil && u.Module.Main && aopcompiler.OwnsDir(u.Module.Dir, root)
}

func (u SourcePackage) local(root string) bool {
	return belowModules(root, u.Dir) && (u.Module == nil || u.InModule(root))
}

func componentDirective(comment string) bool {
	fields := aopcomments.Fields(comment)
	return len(fields) == 1 && fields[0] == "component"
}

// Follow only marked imports reachable from active application packages.
// Explicit roots keep their duplicate checks. Shared dependencies (including
// a direct root reached again through another component) are scanned once.
// The Go build graph has already rejected import cycles and excluded inactive files.
func components(root string, units []SourcePackage) (map[string]string, error) {
	origins := map[string]string{}
	available := make(map[string]SourcePackage, len(units))
	var pending []SourcePackage
	for _, u := range units {
		available[u.ImportPath] = u
		if u.local(root) {
			pending = append(pending, u)
		}
	}
	for len(pending) != 0 {
		u := pending[0]
		pending = pending[1:]
		local := u.local(root)
		seen := map[string]bool{}
		for _, file := range u.Files() {
			path := filepath.Join(u.Dir, file)
			fs := token.NewFileSet()
			f, err := parser.ParseFile(fs, path, nil, parser.ParseComments|parser.ImportsOnly)
			if err != nil {
				return nil, err
			}
			ignored, err := aopcomments.Filter(f)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			for _, d := range f.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.IMPORT || g.Doc == nil {
					continue
				}
				for _, c := range g.Doc.List {
					if ignored[c] || !componentDirective(c.Text) {
						continue
					}
					rel := filepath.Join(u.ImportPath, file)
					if local {
						rel, _ = filepath.Rel(root, path)
					}
					source := filepath.ToSlash(rel) + ":" + strconv.Itoa(fs.Position(c.Pos()).Line)
					if len(g.Specs) != 1 {
						return nil, fmt.Errorf("%s: component requires one blank import", source)
					}
					spec := g.Specs[0].(*ast.ImportSpec)
					id, e := strconv.Unquote(spec.Path.Value)
					if e != nil || spec.Name == nil || spec.Name.Name != "_" || module.CheckImportPath(id) != nil {
						return nil, fmt.Errorf("%s: component requires one blank import", source)
					}
					if prev, ok := origins[id]; ok {
						if !local && !seen[id] {
							seen[id] = true
							continue
						}
						return nil, fmt.Errorf("%s: duplicate component %s, first %s", source, id, prev)
					}
					dep, ok := available[id]
					if !ok || dep.Dir == "" {
						return nil, fmt.Errorf("%s: missing component %s", source, id)
					}
					if dep.local(root) {
						return nil, fmt.Errorf("%s: component %s is already scanned under modules/", source, id)
					}
					seen[id] = true
					origins[id] = source
					pending = append(pending, dep)
				}
			}
		}
	}
	return origins, nil
}

// DependencyBinding describes a target the application compiler cannot weave.
type DependencyBinding struct {
	Required bool
	Message  string
}

// ComponentBindings checks the same transitive component graph as generation.
func ComponentBindings(root string, units []SourcePackage) ([]DependencyBinding, error) {
	// A package-scoped check may start in modules/... itself.
	for _, u := range units {
		if u.InModule(root) && belowModules(u.Module.Dir, root) {
			root = u.Module.Dir
			break
		}
	}
	origins, err := components(root, units)
	if err != nil {
		return nil, err
	}
	return unwovenBindings(root, units, origins)
}

func unwovenBindings(root string, units []SourcePackage, origins map[string]string) ([]DependencyBinding, error) {
	var names []string
	modules := map[string]string{}
	for _, u := range units {
		if _, ok := origins[u.ImportPath]; ok && u.Module != nil && !u.InModule(root) {
			names = append(names, u.ImportPath)
			modules[u.ImportPath] = u.Module.Path
		}
	}
	hooks, err := aopcompiler.ComponentBindings(root, names)
	if err != nil {
		return nil, err
	}
	var result []DependencyBinding
	for _, h := range hooks {
		kind := "optional"
		if h.Required {
			kind = "required"
		}
		message := fmt.Sprintf("module %s: %s binding on %s (%s) cannot be woven by hf build. Move the binding into the application module or call the advice explicitly in the component.", modules[h.Component], kind, h.Target, h.Advice)
		result = append(result, DependencyBinding{h.Required, message})
	}
	return result, nil
}

// Bindings name a package-local interface (or alias to an imported contract).
// Store the canonical type to make aliases and imports resolve identically.
func (a *item) contract(pkg *types.Package) error {
	if len(a.Arguments) == 2 && a.Arguments[1] == "separate" {
		a.Separate = true
	} else if len(a.Arguments) != 1 {
		return fmt.Errorf("bind requires one exported interface and optional separate")
	}
	if !token.IsExported(a.Arguments[0]) {
		return fmt.Errorf("bind requires one exported interface")
	}
	obj, ok := pkg.Scope().Lookup(a.Arguments[0]).(*types.TypeName)
	if !ok {
		return fmt.Errorf("unknown interface %s", a.Arguments[0])
	}
	t, ok := types.Unalias(obj.Type()).(*types.Named)
	if !ok || t.TypeParams().Len() != 0 || !t.Obj().Exported() {
		return fmt.Errorf("bind requires a named, exported, non-generic interface")
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() || iface.NumMethods() == 0 {
		return fmt.Errorf("bind requires a nonempty interface")
	}
	if types.IsInterface(a.typ) || !types.Implements(a.typ, iface) {
		return fmt.Errorf("%s does not implement %s", key(a.typ), key(t))
	}
	a.bound = t
	a.Binding = key(t)
	return nil
}
