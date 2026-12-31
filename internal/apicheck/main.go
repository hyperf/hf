// Command apicheck snapshots the statically exported surface of the framework
// using the selected Go compiler. Run at the module root or pass -root.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const module = "github.com/hyperf/hf"

// Each archived checkout is inspected under its own module path.
var frameworkModules = []string{module, "github.com/hyperf/hyperf-go", "github.com/huangdijia/hyperf-go"}

type unit struct{ ImportPath, Name, Export string }

func public(u unit, prefix string) bool {
	if u.Name == "main" {
		return false
	}
	if u.ImportPath == prefix {
		return true
	}
	p, ok := strings.CutPrefix(u.ImportPath, prefix+"/")
	if !ok {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "archive", "cmd", "labs", "internal", "fixtures", "example", "external", "modules", "wired":
			return false
		}
	}
	return true
}

func signatures(pkg *types.Package, prefix string, homes map[*types.Package]*types.Package) []string {
	var lines []string
	qual := func(p *types.Package) string {
		if home := homes[p]; home != nil {
			p = home
		}
		if p == pkg {
			return ""
		}
		return strings.TrimPrefix(p.Path(), prefix+"/")
	}
	describe := func(t types.Type) string { return types.TypeString(t, qual) }
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Exported() {
			continue
		}
		text := types.ObjectString(obj, qual)
		switch x := obj.(type) {
		case *types.Const:
			text += " = " + x.Val().ExactString()
		case *types.TypeName:
			t, named := types.Unalias(x.Type()).(*types.Named)
			if !x.IsAlias() || (named && t.Obj().Name() == name && homes[t.Obj().Pkg()] == pkg) {
				var params []string
				for i := 0; i < t.TypeParams().Len(); i++ {
					param := t.TypeParams().At(i)
					params = append(params, param.Obj().Name()+" "+describe(param.Constraint()))
				}
				text = "type " + name
				if len(params) > 0 {
					text += "[" + strings.Join(params, ", ") + "]"
				}
				switch def := t.Underlying().(type) {
				case *types.Struct:
					text += " struct"
					for i := 0; i < def.NumFields(); i++ {
						field := def.Field(i)
						if !field.Exported() {
							continue
						}
						line := "field " + name + "." + field.Name() + " " + describe(field.Type())
						if field.Embedded() {
							line += " embedded"
						}
						if tag := def.Tag(i); tag != "" {
							line += " " + tag
						}
						lines = append(lines, line)
					}
				default:
					text += " " + describe(def)
				}
				for i := 0; i < t.NumMethods(); i++ {
					if m := t.Method(i); m.Exported() {
						lines = append(lines, types.ObjectString(m, qual))
					}
				}
			}
		}
		lines = append(lines, text)
	}
	slices.Sort(lines)
	return lines
}

func inspect(root string) (*surface, error) {
	// Resolve each checkout independently so archived modules retain their
	// original package identities when verified against their own snapshot.
	mod := exec.Command("go", "list", "-m", "-f", "{{.Path}}")
	mod.Dir = root
	mod.Env = append(os.Environ(), "GOWORK=off")
	name, err := mod.Output()
	if err != nil {
		return nil, fmt.Errorf("read module: %w", err)
	}
	api := &surface{modulePath: strings.TrimSpace(string(name))}
	if !slices.Contains(frameworkModules, api.modulePath) {
		return nil, fmt.Errorf("unexpected framework module %q", api.modulePath)
	}
	pattern := "./..."
	// The module path stayed the same when the bundle moved to the
	// module root. Identify the archived layout by its bundle source.
	if _, err := os.Stat(filepath.Join(root, "src", "bundle.go")); err == nil {
		if _, err := os.Stat(filepath.Join(root, "bundle.go")); err == nil {
			return nil, fmt.Errorf("mixed framework layouts under %s", root)
		}
		api.legacy = true
		pattern = "./src/..."
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	// An extracted baseline has no VCS metadata of its own. Its enclosing
	// directory must not affect compiler exports.
	cmd := exec.Command("go", "list", "-buildvcs=false", "-mod=readonly", "-deps", "-export", "-json=ImportPath,Name,Export", pattern)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	exports := map[string]string{}
	var paths []string
	for dec.More() {
		var u unit
		if err = dec.Decode(&u); err != nil {
			return nil, err
		}
		// A dependency on the other identity would otherwise be filtered out
		// by public(), silently omitting part of the framework from inspection.
		for _, path := range frameworkModules {
			if path != api.modulePath && (u.ImportPath == path || strings.HasPrefix(u.ImportPath, path+"/")) {
				return nil, fmt.Errorf("module %s mixes framework paths via %s", api.modulePath, u.ImportPath)
			}
		}
		exports[u.ImportPath] = u.Export
		if public(u, api.prefix()) {
			paths = append(paths, u.ImportPath)
		}
	}
	slices.Sort(paths)
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(p string) (io.ReadCloser, error) { return os.Open(exports[p]) })
	for _, path := range paths {
		pkg, err := imp.Import(path)
		if err != nil {
			return nil, err
		}
		api.add(pkg)
	}
	if len(api.lines) == 0 {
		return nil, fmt.Errorf("no public packages under %s", root)
	}
	return api, nil
}

func run() error {
	root := flag.String("root", ".", "source checkout to inspect")
	check := flag.String("check", "", "compare to a committed snapshot")
	base := flag.String("base-root", "", "require compatibility with an earlier checkout")
	moves := flag.Bool("historical-renames", false, "compare archived declarations after the documented package moves")
	flag.Parse()
	if *moves && *base == "" {
		return fmt.Errorf("-historical-renames requires -base-root")
	}
	api, err := inspect(*root)
	if err != nil {
		return err
	}
	if *check != "" {
		expected, err := os.ReadFile(*check)
		if err != nil {
			return err
		}
		if !bytes.Equal(api.snapshot(), expected) {
			return fmt.Errorf("public API differs from %s; generate a separate snapshot and review the diff", filepath.Base(*check))
		}
		fmt.Printf("public API matches %s (%d declarations and fields)\n", filepath.Base(*check), len(api.lines))
	}
	if *base != "" {
		before, err := inspect(*base)
		if err != nil {
			return fmt.Errorf("inspect baseline: %w", err)
		}
		result := "public API compatible"
		if *moves {
			if err := migrateBaseline(before); err != nil {
				return err
			}
			result = "declarations and contracts match after package migration"
		}
		if err := compatible(before, api); err != nil {
			return err
		}
		fmt.Printf("%s: %d previous entries, %d additions, %d baseline contracts checked\n",
			result, len(before.lines), len(api.lines)-len(before.lines), len(before.contracts))
	}
	if *base == "" && *check == "" {
		_, err = os.Stdout.Write(api.snapshot())
	}
	return err
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
