// Package aopcompiler translates annotated Go declarations into typed wrappers.
package aopcompiler

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/hyperf/hf/internal/aopcomments"
)

// RuntimePath is the import path used by declarations and generated wrappers.
const RuntimePath = "github.com/hyperf/hf/aop"
const internalRuntimePath = RuntimePath + "/internal/runtime"

type source struct {
	path   string
	index  int
	data   []byte
	syntax *ast.File
}

type unit struct {
	lang        string
	dependency  bool   // dependencies contribute listeners, not target rules
	binding     string // the one application-owned source when binding into a dependency
	required    map[*ast.ValueSpec][]*ast.CallExpr
	crossWeaves map[*ast.CallExpr]*ast.ValueSpec
	fset        *token.FileSet
	pkg         *types.Package
	info        types.Info
	sizes       types.Sizes
	files       []*source
	deps        *dependencies
	providers   []*provider
	listeners   listeners
	advice      map[types.Object]*target
}

func runtimePackage(path string) bool {
	return path == RuntimePath || path == internalRuntimePath || path == RuntimePath+"/aoptest"
}

func compilerFlag(args []string, name string) string {
	var value string
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--") {
			arg = arg[1:]
		}
		if arg == name && i+1 < len(args) {
			value = args[i+1]
		} else if v, ok := strings.CutPrefix(arg, name+"="); ok {
			value = v
		}
	}
	return value
}

// Compile replaces only the Go inputs for this single compiler invocation.
// The compiler consumes the temporary files synchronously.
func Compile(path, root string, args []string, compile func([]string) error, flags ...string) error {
	return compilePackage(path, root, args, compile, flags, false)
}

// CompileExternal is used only for a package selected by the binding overlay.
func CompileExternal(path, module, root string, args []string, compile func([]string) error, flags ...string) error {
	// With -trimpath cmd/go maps the target package directory to its import
	// path. A binding's //line points into the declaring module instead.
	rules := compilerFlag(args, "-trimpath")
	first, _, _ := strings.Cut(rules, ";")
	if _, dst, ok := strings.Cut(first, "=>"); ok && dst != "" && !filepath.IsAbs(dst) {
		extra := ";" + root + "=>" + module
		if phys := physicalDir(root); phys != root {
			extra += ";" + phys + "=>" + module
		}
		args = setTrimPath(slices.Clone(args), rules+extra)
	}
	return compilePackage(path, root, args, compile, flags, true)
}

// CompileDependency enables registration bridges and cache invalidation
// without weaving targets in dependencies outside the binding overlay.
func CompileDependency(args []string, compile func([]string) error, flags ...string) error {
	return compilePackage(compilerFlag(args, "-p"), "", args, compile, flags, false)
}

func compilePackage(path, root string, args []string, compile func([]string) error, flags []string, external bool) error {
	if path == RuntimePath {
		return compileFacade(args, compile)
	}
	if runtimePackage(path) || slices.Contains(args, "-std") {
		return compile(args)
	}
	// cmd/go appends absolute source filenames after the compiler flags.
	// Flag values such as -p github.com/nats-io/nats.go are not inputs.
	first := len(args)
	for first > 0 && strings.HasSuffix(args[first-1], ".go") && filepath.IsAbs(args[first-1]) {
		first--
	}
	files := make([]*source, 0, len(args)-first)
	for i := first; i < len(args); i++ {
		arg := args[i]
		data, err := os.ReadFile(arg)
		if err != nil {
			return err
		}
		files = append(files, &source{path: arg, index: i, data: data})
	}
	// The proxy uses the original package graph. Generated compiler inputs
	// such as covervars.go can live inside an unrelated module.
	u := &unit{files: files, dependency: root == ""}
	if external {
		// The binding and runtime inputs can both live under the app
		// (e.g. TMPDIR inside the module). Only the virtual package
		// directory establishes ownership of an overlaid target.
		overlay, err := OverlayFiles(flags)
		if err != nil {
			return err
		}
		for virtual, backing := range overlay {
			if filepath.Base(virtual) != virtualBinding {
				continue
			}
			i := slices.IndexFunc(files, func(f *source) bool { return f.originalPath() == backing })
			if i < 0 {
				continue
			}
			dir, err := filepath.EvalSymlinks(filepath.Dir(virtual))
			if err != nil {
				return err
			}
			local, err := ownsDirectory(root, dir)
			if err != nil {
				return err
			}
			if local && hasForeignVirtualGoMod(root, dir, overlay) {
				local = false
			}
			u.dependency = !local
			u.binding = files[i].path
			break
		}
		if u.binding == "" {
			return fmt.Errorf("aop: missing external binding source for %s", path)
		}
	}
	bound := !u.dependency || external
	if bound && slices.ContainsFunc(files, func(f *source) bool { return marked(f.data) }) {
		return u.compile(path, args, compile, flags)
	}
	if !bound && slices.ContainsFunc(files, func(f *source) bool {
		return bytes.Contains(f.data, []byte("OnAnnotation")) || bytes.Contains(f.data, []byte(bridgePrefix))
	}) {
		cfg := compilerFlag(args, "-importcfg")
		if cfg != "" {
			imports, err := os.ReadFile(cfg)
			if err != nil {
				return err
			}
			if importcfgHas(imports, RuntimePath) {
				return u.compile(path, args, compile, flags)
			}
		}
	}
	// An exported aspect can use an alias to Point without directly
	// importing aop, or re-export an aspect from a stamped dependency.
	if needsFastStamp(files, args) {
		tree, err := parser.ParseFile(token.NewFileSet(), files[0].path, files[0].data, parser.PackageClauseOnly)
		if err != nil {
			return compile(args)
		}
		return compileExtra("hf_point_inputs.go", pointStamp(tree.Name.Name, files, compilerFlag(args, "-buildid")), args, compile)
	}
	return compile(args)
}

func (u *unit) compile(path string, args []string, compile func([]string) error, flags []string) error {
	u.fset = token.NewFileSet()
	u.lang = compilerFlag(args, "-lang")
	deps, err := imports(u.fset, compilerFlag(args, "-importcfg"))
	if err != nil {
		return err
	}
	deps.flags = flags
	if err := u.check(path, deps); err != nil {
		// Go 1.28 separates compiler-private archives from public type data.
		// Only retry this format mismatch. Keep the actual compiler inputs and
		// resolve the imports with the same build selection and no proxy.
		if !strings.Contains(err.Error(), "(compiler private)") {
			return err
		}
		if err := u.publicImports(path, flags); err != nil {
			return err
		}
	}
	targets, err := u.plan()
	if err != nil {
		return err
	}
	targets = wovenTargets(targets)
	buildID := compilerFlag(args, "-buildid")
	stamp := u.pointStamp(buildID)
	if stamp == nil && slices.ContainsFunc(u.pkg.Scope().Names(), token.IsExported) && importsStampedArchive(args) {
		stamp = pointStamp(u.pkg.Name(), u.files, buildID)
	}
	needEntries := len(targets) > 0 || len(u.providers) > 0 || len(u.listeners) > 0
	emit := needEntries || len(u.required) > 0 || len(u.crossWeaves) > 0
	if !emit && stamp == nil {
		return compile(args)
	}
	dir, err := os.MkdirTemp("", "hf-aop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	updated := slices.Clone(args)
	if emit {
		if err := u.emit(dir, &updated, targets, needEntries); err != nil {
			return err
		}
	}
	if stamp != nil {
		file := filepath.Join(dir, "hf_point_inputs.go")
		if err := os.WriteFile(file, stamp, 0600); err != nil {
			return err
		}
		updated = append(updated, file)
	}
	return compile(trimPaths(updated, dir))
}

const bridgePrefix = "HF_AOP_Bridge_"
const bridgeContext = bridgePrefix + "Context"

// Generated wrappers outside the aop tree cannot import its internal runtime.
// Add typed entry points to aop only while compiling with HF.
//
//go:embed facade.go.tmpl
var facade []byte

func compileFacade(args []string, compile func([]string) error) error {
	cfg, err := os.ReadFile(compilerFlag(args, "-importcfg"))
	if err != nil {
		return err
	}
	// Let legacy applications build normally unless they use bindings.
	// The declaration checker reports the migration at the call site.
	if !importcfgHas(cfg, internalRuntimePath) {
		return compile(args)
	}
	return compileExtra("hf_facade.go", facade, args, compile)
}

// importcfgHas reports whether cfg binds path directly (packagefile) or through
// an importmap (e.g. -coverpkg test variants or vendoring).
func importcfgHas(cfg []byte, path string) bool {
	for line := range strings.Lines(string(cfg)) {
		key, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || (key != "packagefile" && key != "importmap") {
			continue
		}
		name, _, ok := strings.Cut(rest, "=")
		if ok && name == path {
			return true
		}
	}
	return false
}

func compileExtra(name string, data []byte, args []string, compile func([]string) error) error {
	dir, err := os.MkdirTemp("", "hf-aop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, data, 0600); err != nil {
		return err
	}
	return compile(trimPaths(append(slices.Clone(args), file), dir))
}

// A caller's build action depends on the content of its imported archive.
// Point analysis also reads code that the compiler may optimize away. Give
// that input a compiler-only exported constant. Go 1.28 keys consumer builds
// on export data alone, so a private symbol no longer invalidates them.
func (u *unit) pointStamp(buildID string) []byte {
	if len(u.listeners) == 0 {
		for obj := range u.advice {
			fn := obj.(*types.Func)
			if !fn.Exported() {
				continue
			}
			if u.potentialAspect(fn.Signature()) {
				return pointStamp(u.pkg.Name(), u.files, buildID)
			}
			// Consumers also inspect the bodies of deferred Point helpers.
			for param := range fn.Signature().Params().Variables() {
				if named(param.Type(), RuntimePath, "Point") {
					return pointStamp(u.pkg.Name(), u.files, buildID)
				}
			}
		}
		return nil
	}
	// A registration can forward to another package. Its caller reads the
	// actual Process body even if the compiler elides it from export data.
	files := slices.Clone(u.files)
	seen := map[string]bool{}
	for _, l := range u.listeners {
		for _, h := range l.hooks {
			path := h.fn.Pkg().Path()
			if owner := u.deps.source[path]; owner != nil && !seen[path] {
				files = append(files, owner.files...)
				seen[path] = true
			}
		}
	}
	return pointStamp(u.pkg.Name(), files, buildID)
}

func pointStamp(pkg string, files []*source, buildID string) []byte {
	h := sha256.New()
	// cmd/go's compile action includes the export IDs of direct imports.
	// Carry that identity through each stamped package: if an indirect
	// deferred helper changes, the aspect's own source may be unchanged
	// but its consumer still needs to recheck the helper body.
	fmt.Fprintf(h, "build:%d:%s\n", len(buildID), buildID)
	for _, file := range files {
		fmt.Fprintf(h, "%d:", len(file.data))
		h.Write(file.data)
	}
	return fmt.Appendf(nil, "package %s\nconst HF_AOP_Stamp_%x = 0\n", pkg, h.Sum(nil))
}

func hasDirectiveBytes(data []byte) bool {
	return aopcomments.HasDirective(data, "annotation", "before", "aspect", "after", "repeat")
}

func marked(data []byte) bool {
	if hasDirectiveBytes(data) || bytes.Contains(data, []byte(RuntimePath)) {
		return true
	}
	// Escaped imports can hide the package path, but not its identifiers.
	if bytes.IndexByte(data, '\\') >= 0 {
		for _, name := range []string{"Weave", "Match", "With", "Require", "OnAnnotation", "Bind", "Annotate", "Before", "Around", "Tag", bridgePrefix} {
			if bytes.Contains(data, []byte(name)) {
				return true
			}
		}
	}
	return false
}

// An exported Point signature can use type aliases from another package
// without naming this runtime at all. Check the declaration shape before
// skipping a package that might need a cache stamp.
func mayExportPoint(data []byte) bool {
	if !bytes.Contains(data, []byte("func")) {
		return false
	}
	file, err := parser.ParseFile(token.NewFileSet(), "", data, parser.SkipObjectResolution)
	if err != nil {
		return true
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !fn.Name.IsExported() {
			continue
		}
		if fn.Type.Params.NumFields() == 2 && fn.Type.Results.NumFields() == 1 {
			return true
		}
		// A deferred helper need not have the signature of an aspect.
		// A named type (including a local, imported or generic alias) can be Point.
		if fn.Recv == nil {
			for _, param := range fn.Type.Params.List {
				base, _ := unwrapInstantiation(param.Type)
				switch typ := base.(type) {
				case *ast.SelectorExpr:
					return true
				case *ast.Ident:
					if types.Universe.Lookup(typ.Name) == nil {
						return true
					}
				}
			}
		}
	}
	return false
}

func needsFastStamp(files []*source, args []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if mayExportPoint(f.data) {
			return true
		}
	}
	return hasExportedDecl(files) && importsStampedArchive(args)
}

func importsStampedArchive(args []string) bool {
	cfg := compilerFlag(args, "-importcfg")
	if cfg == "" {
		return false
	}
	data, err := os.ReadFile(cfg)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(data)) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "packagefile ")
		if !ok {
			continue
		}
		path, archive, ok := strings.Cut(rest, "=")
		if !ok || !advicePackage(path) {
			continue
		}
		if bytes.Contains(archiveExportData(archive), []byte("HF_AOP_Stamp_")) {
			return true
		}
	}
	return false
}

// Read only the __.PKGDEF export section of a Go archive so _go_.o machine
// code and string literals are neither read nor matched.
func archiveExportData(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	const arMagic = "!<arch>\n"
	var head [len(arMagic) + 60]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return head[:n]
		}
		return nil
	}
	if string(head[:len(arMagic)]) != arMagic {
		rest, err := io.ReadAll(f)
		if err != nil {
			return nil
		}
		return append(head[:n], rest...)
	}
	hdr := head[len(arMagic):]
	if strings.TrimSpace(string(hdr[:16])) != "__.PKGDEF" {
		return nil
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
	if err != nil || size <= 0 || size > 64<<20 {
		return nil
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil
	}
	return buf
}

func hasExportedDecl(files []*source) bool {
	for _, f := range files {
		file, err := parser.ParseFile(token.NewFileSet(), "", f.data, parser.SkipObjectResolution)
		if err != nil {
			return true
		}
		for _, d := range file.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				if decl.Name.IsExported() {
					return true
				}
			case *ast.GenDecl:
				if decl.Tok != token.TYPE && decl.Tok != token.VAR {
					continue
				}
				for _, s := range decl.Specs {
					switch spec := s.(type) {
					case *ast.TypeSpec:
						if spec.Name.IsExported() {
							return true
						}
					case *ast.ValueSpec:
						if slices.ContainsFunc(spec.Names, (*ast.Ident).IsExported) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// Pre-module GOMODCACHE copies expose a synthetic go.mod only through the
// overlay. Treat that virtual file as a foreign module boundary when TMPDIR
// lies inside the application module.
func hasForeignVirtualGoMod(root, dir string, overlay map[string]string) bool {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	rootMod := filepath.Join(root, "go.mod")
	virtualMods := make(map[string]bool)
	for virtual := range overlay {
		if filepath.Base(virtual) != "go.mod" {
			continue
		}
		modDir := filepath.Dir(virtual)
		if resolved, err := filepath.EvalSymlinks(modDir); err == nil {
			modDir = resolved
		}
		modPath := filepath.Join(modDir, "go.mod")
		if modPath != rootMod {
			virtualMods[modPath] = true
		}
	}
	if len(virtualMods) == 0 {
		return false
	}
	for {
		if virtualMods[filepath.Join(dir, "go.mod")] {
			return true
		}
		parent := filepath.Dir(dir)
		if dir == parent || dir == root {
			return false
		}
		dir = parent
	}
}

// SkipScopeDir excludes directories from -V=full cache scope hashing.
func SkipScopeDir(name string) bool {
	return name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".")
}

// HashModuleScope writes a deterministic digest input for root's ownership
// boundary: active module file directives referencing module (or its subpaths) plus
// sorted relative paths of top-level nested go.mod directories under root.
// Unrelated third-party dependencies and comments are excluded so GOCACHE
// remains warm while nested module split/merge invalidates accurately.
func HashModuleScope(w io.Writer, module, root, modFile string) error {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	root = resolved
	data, err := os.ReadFile(modFile)
	if err != nil {
		return err
	}
	prefix := module + "/"
	for line := range strings.Lines(string(data)) {
		code, _, _ := strings.Cut(line, "//")
		fields := strings.Fields(code)
		if len(fields) == 0 || fields[0] == "module" {
			continue
		}
		if slices.ContainsFunc(fields, func(f string) bool {
			tok := strings.Trim(f, "\"`")
			return tok == module || strings.HasPrefix(tok, prefix)
		}) {
			norm := strings.Join(fields, " ")
			if _, err := fmt.Fprintf(w, "mod:%d:%s\n", len(norm), norm); err != nil {
				return err
			}
		}
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != root && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)) {
				return nil
			}
			return err
		}
		if path == root {
			return nil
		}
		isDir := d.IsDir()
		if !isDir {
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			if target, err := os.Stat(path); err != nil || !target.IsDir() {
				return nil
			}
		}
		if SkipScopeDir(d.Name()) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Stat(filepath.Join(path, "go.mod"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if _, err := fmt.Fprintf(w, "submod:%d:%s\n", len(slash), slash); err != nil {
			return err
		}
		if isDir {
			return filepath.SkipDir
		}
		return nil
	})
}

func (f *source) originalPath() string {
	file, data := f.path, f.data
	// Both cmd/cgo and cmd/cover stage inputs outside the module.
	if strings.HasSuffix(file, ".cgo1.go") {
		data, _ = bytes.CutPrefix(data, []byte("// Code generated by cmd/cgo; DO NOT EDIT.\n\n"))
	}
	if (strings.HasSuffix(file, ".cover.go") || strings.HasSuffix(file, ".cgo1.go")) && bytes.HasPrefix(data, []byte("//line ")) {
		line, _, _ := bytes.Cut(data, []byte("\n"))
		file = strings.TrimSuffix(string(line[len("//line "):]), ":1:1")
	}
	return file
}

// OwnsDir reports whether dir belongs to this module, using the same nearest
// go.mod as the build proxy. A workspace can contain several main modules.
func OwnsDir(root, dir string) bool {
	if root == dir {
		return true
	}
	ok, err := ownsDirectory(root, dir)
	return err == nil && ok
}

func ownsDirectory(root, path string) (bool, error) {
	owner, err := os.Stat(filepath.Join(root, "go.mod"))
	if err != nil {
		return false, err
	}
	if owner.IsDir() {
		return false, fmt.Errorf("%s: go.mod is a directory", root)
	}
	dir, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for {
		mod, err := os.Stat(filepath.Join(dir, "go.mod"))
		if err == nil && !mod.IsDir() {
			return os.SameFile(mod, owner), nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		parent := filepath.Dir(dir)
		if dir == parent || filepath.Base(dir) == "vendor" || filepath.Base(dir) == "node_modules" {
			return false, nil
		}
		dir = parent
	}
}

// Strip the staging directory from the archive while preserving the
// caller's rewrites for original sources and //line directives.
func trimPaths(args []string, dir string) []string {
	return setTrimPath(args, dir+"=>;"+compilerFlag(args, "-trimpath"))
}

func setTrimPath(args []string, rules string) []string {
	for i, arg := range slices.Backward(args) {
		switch {
		case arg == "-trimpath" && i+1 < len(args):
			args[i+1] = rules
			return args
		case strings.HasPrefix(arg, "-trimpath="):
			args[i] = "-trimpath=" + rules
			return args
		}
	}
	return slices.Insert(args, 0, "-trimpath", rules)
}

func (f *source) parse(fset *token.FileSet, flags ...string) error {
	// Restore physical locations for diagnostics and generated code, but
	// keep the cache stamp input (f.data) independent of the checkout.
	data := f.data
	if len(flags) > 0 && bytes.Contains(data, []byte("// Code generated by hf aop; DO NOT EDIT.")) {
		o, err := readOverlay(flags)
		if err != nil {
			return err
		}
		for virtual, backing := range o.Replace {
			name := filepath.Base(virtual)
			if (name == virtualBinding || name == internalTestBinding) && backing == f.originalPath() {
				data = o.restoreBindingLines(data)
				break
			}
		}
	}
	tree, err := parser.ParseFile(fset, f.path, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	f.syntax = tree
	return nil
}

// Reuse the exact archives selected by cmd/go for this test variant, platform
// and build tags. The compiler proxy must not resolve imports on its own.
func (u *unit) check(path string, deps *dependencies) error {
	u.deps = deps
	for _, f := range u.files {
		if err := f.parse(u.fset, deps.flags...); err != nil {
			return err
		}
	}
	return u.typecheck(path)
}

func (u *unit) typecheck(path string) error {
	var trees []*ast.File
	for _, f := range u.files {
		trees = append(trees, f.syntax)
	}
	arch := os.Getenv("GOARCH")
	if arch == "" {
		arch = runtime.GOARCH
	}
	u.info = types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Implicits:  map[ast.Node]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Uses:       map[*ast.Ident]types.Object{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	u.sizes = types.SizesFor("gc", arch)
	if u.sizes == nil {
		return fmt.Errorf("unsupported GOARCH %q", arch)
	}
	config := types.Config{Importer: u.deps, Sizes: u.sizes, GoVersion: u.lang}
	pkg, err := config.Check(path, u.fset, trees, &u.info)
	u.pkg = pkg
	return err
}

func imports(fset *token.FileSet, cfg string) (*dependencies, error) {
	paths := map[string]string{}
	aliases := map[string]string{}
	if cfg != "" {
		data, err := os.ReadFile(cfg)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(data)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
			name, path, _ := strings.Cut(value, "=")
			switch key {
			case "packagefile":
				paths[name] = path
			case "importmap":
				aliases[name] = path
			}
		}
	}
	return newDependencies(fset, paths, aliases), nil
}

func archiveImporter(fset *token.FileSet, paths, aliases map[string]string) types.Importer {
	return importer.ForCompiler(fset, "gc", func(name string) (io.ReadCloser, error) {
		if mapped := aliases[name]; mapped != "" {
			name = mapped
		}
		file, ok := paths[name]
		if !ok {
			return nil, fmt.Errorf("no compiler archive for %q", name)
		}
		return os.Open(filepath.Clean(file))
	})
}

func (u *unit) errorf(pos token.Pos, format string, args ...any) error {
	return fmt.Errorf("%s: %s", u.fset.Position(pos), fmt.Sprintf(format, args...))
}
