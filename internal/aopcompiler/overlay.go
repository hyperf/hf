package aopcompiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	virtualBinding = "zz_hf_aop_bind.go"
	virtualRuntime = "zz_hf_aop_rt.go"
)

// Overlay describes the files passed to cmd/go. No project or dependency
// sources are edited. Close discards only this invocation's temporary files.
type Overlay struct {
	Replace map[string]string
	// Origins maps binding source names back to the declaring files. Only HF
	// consumes this side of the overlay; cmd/go hashes the virtual Go files.
	Origins            map[string]string `json:",omitempty"`
	NamedFiles         []string          `json:"-"`
	UsesAOP            bool              `json:"-"`
	HasToolExec        bool              `json:"-"`
	ModFile            string            `json:"-"`
	Root               string            `json:"-"`
	nonlocal           []string
	targets            []string
	original           map[string]string
	tmp                string
	sites              []coverSite
	profile, outputDir string
}

func (o *Overlay) ensureTempDir() error {
	if o.tmp != "" {
		return nil
	}
	var err error
	o.tmp, err = os.MkdirTemp("", "hf-aop-overlay-")
	return err
}

func (o *Overlay) Close() {
	if o.tmp != "" {
		os.RemoveAll(o.tmp)
	}
}

func (o *Overlay) Targets() []string { return o.targets }

type goEnv struct {
	GOWORK, GOMOD, GOMODCACHE, GOFLAGS string
	modFile                            string
}

func bindingEnv(dir string) (goEnv, error) {
	var env goEnv
	cmd := exec.Command("go", "env", "-json", "GOWORK", "GOMOD", "GOMODCACHE", "GOFLAGS")
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		return env, err
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, err
	}
	return env, nil
}

func physicalDir(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func (env goEnv) bindingRoots() []string {
	var roots, resolved []string
	add := func(file string) {
		dir := filepath.Dir(file)
		phys := physicalDir(dir)
		if !slices.Contains(resolved, phys) {
			roots = append(roots, dir)
			resolved = append(resolved, phys)
		}
	}
	if env.GOMOD != "" && env.GOMOD != os.DevNull {
		add(env.GOMOD)
	}
	if env.GOWORK != "" && env.GOWORK != "off" {
		add(env.GOWORK)
	}
	return roots
}

// CheckLegacyBindings fails fast if a project still has a .hf/aop directory
// with Go binding files after the migration to in-source cross-package Weave.
func CheckLegacyBindings(roots ...string) error {
	legacy := func(path string) error {
		return fmt.Errorf("aop: .hf/aop bindings are no longer supported (%s); declare cross-package rules directly in Go source with aop.Weave or aop.Match(...).In(pkgPath)", path)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		// Do not follow symlinks, including the parent of the binding tree.
		parent := filepath.Join(root, ".hf")
		info, err := os.Lstat(parent)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return legacy(parent)
		}
		dir := filepath.Join(parent, "aop")
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == dir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.Type()&fs.ModeSymlink != 0 || !d.IsDir() && (path == dir || strings.HasSuffix(path, ".go")) {
				return legacy(path)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Cross-package analysis must never launch another copy of the proxy.
func goList(dir string, flags, targets []string, options ...string) ([]byte, error) {
	args := slices.Concat([]string{"list", "-toolexec="}, options, flags, targets)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w\n%s", strings.Join(targets, " "), err, strings.TrimSpace(stderr.String()))
	}
	return data, nil
}

type overlayMode uint8

const (
	inspectSources overlayMode = iota
	buildCommands
	buildTests
)

// NewOverlay prepares the active production files for inspection or building.
func NewOverlay(dir string, flags []string, patterns ...string) (*Overlay, error) {
	return newOverlay(dir, flags, patterns, inspectSources)
}

// BuildOverlay discovers cross-package Weave rules and runtime imports in one
// dependency pass. The Go command and its tools share one overlay.
func BuildOverlay(dir string, flags, patterns []string, tests bool) (*Overlay, error) {
	mode := buildCommands
	if tests {
		mode = buildTests
	}
	return newOverlay(dir, flags, patterns, mode)
}

func newOverlay(dir string, flags, patterns []string, mode overlayMode) (*Overlay, error) {
	for _, pattern := range patterns {
		if pattern == "" || strings.HasPrefix(pattern, "-") {
			return nil, fmt.Errorf("expected a Go package pattern, got %q", pattern)
		}
	}
	o := &Overlay{
		Replace:  make(map[string]string),
		original: make(map[string]string),
	}
	env, err := bindingEnv(dir)
	if err != nil {
		return nil, err
	}
	if env.GOMOD != "" && env.GOMOD != os.DevNull {
		o.Root, o.ModFile = filepath.Dir(env.GOMOD), env.GOMOD
	}
	if err := CheckLegacyBindings(env.bindingRoots()...); err != nil {
		return nil, err
	}
	if compilerFlag(flags, "-overlay") != "" {
		// The caller has already selected the build's overlay.
		return o, nil
	}
	// GOFLAGS accepts whole arguments in single or double quotes.
	for rest := strings.TrimSpace(env.GOFLAGS); rest != ""; rest = strings.TrimSpace(rest) {
		arg := rest
		if rest[0] == '\'' || rest[0] == '"' {
			var ok bool
			arg, rest, ok = strings.Cut(rest[1:], rest[:1])
			if !ok {
				return nil, errors.New("aop: unterminated quote in GOFLAGS")
			}
		} else if i := strings.IndexAny(rest, " \t\n\r"); i >= 0 {
			arg, rest = rest[:i], rest[i:]
		} else {
			rest = ""
		}
		key, value, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch key {
		case "coverprofile", "test.coverprofile":
			o.profile = value
		case "outputdir", "test.outputdir":
			o.outputDir = value
		case "modfile":
			env.modFile = value
		case "toolexec":
			o.HasToolExec = true
		case "overlay":
			return nil, errors.New("aop: cannot combine GOFLAGS -overlay with HF overlays")
		}
	}
	if file := compilerFlag(flags, "-modfile"); file != "" {
		env.modFile = file
	}
	if env.modFile != "" {
		o.ModFile = env.modFile
	}
	if o.ModFile != "" && !filepath.IsAbs(o.ModFile) {
		o.ModFile, err = filepath.Abs(filepath.Join(dir, o.ModFile))
		if err != nil {
			return nil, err
		}
	}
	if len(patterns) > 0 {
		if err := o.prepare(dir, flags, patterns, mode, env); err != nil {
			o.Close()
			return nil, err
		}
	}
	return o, nil
}

type moduleCopy struct {
	version, dir string
}

func (o *Overlay) resolveCrossBundles(
	bundles map[string]*crossBundle,
	pkgs map[string]listedPackage,
	env goEnv,
) error {
	if len(bundles) == 0 {
		return nil
	}
	if err := o.ensureTempDir(); err != nil {
		return err
	}
	o.UsesAOP = true
	o.targets = slices.Sorted(maps.Keys(bundles))

	modCache := physicalDir(env.GOMODCACHE)
	copies := map[string]moduleCopy{}
	for _, path := range o.targets {
		b := bundles[path]
		p := pkgs[path]
		dir := p.Dir
		// cmd/go rejects overlays inside GOMODCACHE. Reuse one isolated
		// module copy for all selected packages from the same module.
		m := p.Module
		physical := physicalDir(dir)
		if rel, err := filepath.Rel(modCache, physical); err == nil && filepath.IsLocal(rel) {
			if m == nil || m.Dir == "" || m.Version == "" {
				return fmt.Errorf("cannot isolate module for %s", path)
			}
			if copies[m.Path].dir == "" {
				private := filepath.Join(o.tmp, fmt.Sprintf("mod%d", len(copies)))
				dst, err := m.materialize(env.GOMODCACHE, private)
				if err != nil {
					return err
				}
				// Pre-module releases have no go.mod in the zip. Expose
				// Go's synthetic .mod without changing the verified copy.
				mod := filepath.Join(dst, "go.mod")
				if _, err := os.Lstat(mod); errors.Is(err, fs.ErrNotExist) {
					if m.source().GoMod == "" {
						return fmt.Errorf("missing go.mod for %s", path)
					}
					o.Replace[mod] = m.source().GoMod
				} else if err != nil {
					return err
				}
				copies[m.Path] = moduleCopy{version: m.Version, dir: dst}
			}
			rel, err := filepath.Rel(physicalDir(m.Dir), physical)
			if err != nil || !filepath.IsLocal(rel) {
				return fmt.Errorf("invalid package directory for %s", path)
			}
			o.original[path] = dir
			dir = filepath.Join(copies[m.Path].dir, rel)
		}
		if err := o.addBinding(filepath.Join(dir, virtualBinding), b); err != nil {
			return err
		}
	}
	if len(copies) == 0 {
		return nil
	}
	return o.replaceModules(copies, env)
}

func (o *Overlay) addBinding(path string, b *crossBundle) error {
	if o.Origins == nil {
		o.Origins = make(map[string]string)
	}
	for i, d := range b.decls {
		name := d.directiveName(i)
		o.Origins[name] = d.pos.Filename
		if name != d.sourceName() && filepath.Base(path) == virtualBinding {
			end := d.fset.PositionFor(d.call.End(), false)
			o.sites = append(o.sites, coverSite{
				original: d.sourceName(), copy: b.targetPkg + "/" + filepath.Base(name),
				start: coverPoint{d.pos.Line, d.pos.Column}, end: coverPoint{end.Line, end.Column},
			})
		}
	}
	return o.addSource(path, b.source)
}

// Scan comments so a literal //line directive inside a multiline
// string in a provider survives the rewrite.
func (o *Overlay) restoreBindingLines(data []byte) []byte {
	var out bytes.Buffer
	var scan scanner.Scanner
	file := token.NewFileSet().AddFile("", -1, len(data))
	scan.Init(file, data, func(token.Position, string) {}, scanner.ScanComments)
	offset := 0
	for {
		pos, kind, lit := scan.Scan()
		if kind == token.EOF {
			break
		}
		if kind != token.COMMENT {
			continue
		}
		const marker = "//line "
		if rest, ok := strings.CutPrefix(lit, marker); ok {
			path, _, _ := strings.Cut(rest, ":")
			if name := o.Origins[path]; name != "" {
				start := file.Offset(pos) + len(marker)
				out.Write(data[offset:start])
				out.WriteString(name)
				offset = start + len(path)
			}
		}
	}
	out.Write(data[offset:])
	return out.Bytes()
}

func (o *Overlay) addSource(path string, src []byte) error {
	if _, err := os.Lstat(path); err == nil || o.Replace[path] != "" {
		return fmt.Errorf("refusing to shadow %s", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := o.ensureTempDir(); err != nil {
		return err
	}
	backing := filepath.Join(o.tmp, fmt.Sprintf("source%d.go", len(o.Replace)))
	if err := os.WriteFile(backing, src, 0600); err != nil {
		return err
	}
	o.Replace[path] = backing
	return nil
}

func (o *Overlay) replaceModules(copies map[string]moduleCopy, env goEnv) error {
	if env.modFile != "" {
		return errors.New("aop: cannot combine cached module targets with -modfile")
	}
	kind, file := "mod", env.GOMOD
	if env.GOWORK != "" && env.GOWORK != "off" {
		kind, file = "work", env.GOWORK
	}
	shadow := filepath.Join(o.tmp, "go."+kind)
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := os.WriteFile(shadow, src, 0600); err != nil {
		return err
	}
	args := []string{kind, "edit"}
	for _, path := range slices.Sorted(maps.Keys(copies)) {
		c := copies[path]
		if c.version != "" {
			args = append(args, "-dropreplace="+path+"@"+c.version)
		}
		args = append(args, "-replace="+path+"="+c.dir)
	}
	cmd := exec.Command("go", append(args, shadow)...)
	cmd.Dir = filepath.Dir(file)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("aop: temporary go.%s: %w: %s", kind, err, out)
	}
	o.Replace[file] = shadow
	return nil
}

func (o *Overlay) Flags(flags []string) ([]string, error) {
	if len(o.Replace) == 0 {
		return flags, nil
	}
	data, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	if err := o.ensureTempDir(); err != nil {
		return nil, err
	}
	path := filepath.Join(o.tmp, "overlay.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	return append(slices.Clone(flags), "-overlay="+path), nil
}

// go list reports the virtual filename. Read the same backing file passed
// to the compiler, including for source analysis of imported advice.
func OverlayFiles(flags []string) (map[string]string, error) {
	o, err := readOverlay(flags)
	if err != nil {
		return nil, err
	}
	return o.Replace, nil
}

func readOverlay(flags []string) (*Overlay, error) {
	path := compilerFlag(flags, "-overlay")
	if path == "" {
		return &Overlay{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var o Overlay
	if err := json.Unmarshal(data, &o); err != nil {
		return nil, err
	}
	return &o, nil
}
