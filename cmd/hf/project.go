package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/build"
	"go/format"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/hyperf/hf"
	"github.com/hyperf/hf/config"
	"github.com/hyperf/hf/internal/compiler"
	"golang.org/x/mod/module"
)

// version is set by the distribution build. go install records the module
// version in build info. Unstamped development builds never claim a release.
var version string

func cliVersion() string {
	v := version
	if v == "" {
		if info, ok := debug.ReadBuildInfo(); ok {
			v = info.Main.Version
		}
	}
	if v == "" || v == "(devel)" {
		v = "devel"
	}
	return v
}

func versionString() string {
	return fmt.Sprintf("hf %s %s %s/%s", cliVersion(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func appRoot(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "modules")); os.IsNotExist(err) {
		if info, e := os.Stat(filepath.Join(dir, "src", "modules")); e == nil && info.IsDir() {
			return filepath.Join(dir, "src")
		}
	}
	return dir
}

func goOutput(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (o *projectOutput) doctor(dir string) error {
	fmt.Fprintln(o.text, versionString())
	info, err := goOutput(dir, "list", "-m", "-json", hf.Framework)
	if err != nil {
		return dependencyFailure(err)
	}
	var dep struct {
		Main    bool
		Version string
		Replace *struct{ Version string }
	}
	if err = json.Unmarshal(info, &dep); err != nil {
		return err
	}
	mode := dep.Version
	switch {
	case dep.Main:
		mode = "source"
	case dep.Replace != nil:
		mode = "replacement"
		if dep.Replace.Version != "" {
			mode += " " + dep.Replace.Version
		}
	}
	fmt.Fprintln(o.text, "framework", hf.Framework, mode)

	plan, err := compiler.Generate(dir, true)
	if err != nil {
		return assemblyFailure(fmt.Errorf("assembly: %w", err))
	}
	if used, err := checkAOP(dir); err != nil {
		return fmt.Errorf("aop: %w", err)
	} else if used {
		fmt.Fprintln(o.text, "aop OK")
	}
	var values map[string]any
	var source string
	if plan.UsesProfile() {
		values, source, err = loadProjectProfile(dir, plan.ComponentMounts()...)
		if err != nil {
			return diagnostic("invalid_configuration", "Profile validation failed.", "Check HF_ENV, HF_CONFIG_DIR, HF_SECRETS_DIR and the selected JSON files.", err)
		}
		fmt.Fprintf(o.text, "profile files OK (source %s)\n", source)
	}
	if _, err = config.LoadRuntime(config.New(values), os.LookupEnv); err != nil {
		return diagnostic("invalid_configuration", "Runtime configuration is invalid.", "Check the HTTP and shutdown settings and their environment overrides.", err)
	}
	o.data = struct {
		assemblyResult
		HFVersion      string `json:"hf_version"`
		Framework      string `json:"framework"`
		ProfileChecked bool   `json:"profile_checked"`
		ProfileSource  string `json:"profile_source,omitempty"`
	}{assemblyResult{dir, len(plan.Entries), len(plan.Construction)}, cliVersion(), mode, plan.UsesProfile(), source}
	fmt.Fprintln(o.text, "runtime environment OK")
	_, err = fmt.Fprintf(o.text, "assembly OK (%d declarations, %d constructors)\n", len(plan.Entries), len(plan.Construction))
	return err
}

func (o *projectOutput) newProject(args []string) error {
	var opts hf.ProjectOptions
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for key, dest := range map[string]*string{"require": &opts.Version, "preset": &opts.Preset} {
		flags.Func(key, "", func(v string) error {
			if v == "" || *dest != "" {
				return errors.New("expected one non-empty value")
			}
			*dest = v
			return nil
		})
	}
	flags.Func("with", "", func(v string) error { opts.With = append(opts.With, strings.Split(v, ",")...); return nil })
	if err := flags.Parse(args); err != nil {
		return o.invalidArguments(fmt.Errorf("%w\n%s", err, usage))
	}
	args = flags.Args()
	if len(args) < 1 || len(args) > 2 || strings.HasPrefix(args[0], "-") || args[0] == "" {
		return o.invalidArguments(errors.New(usage))
	}
	name := "example.org/orders"
	if len(opts.With) > 0 || opts.Preset == "minimal" || opts.Preset == "service" {
		name = "example.org/app"
	}
	if len(args) == 2 {
		name = args[1]
	}
	// A new module is not a member of a parent's workspace. Scope this to
	// the single CLI invocation and never change go.work or go env -w.
	previous, had := os.LookupEnv("GOWORK")
	if err := os.Setenv("GOWORK", "off"); err != nil {
		return err
	}
	defer func() {
		if had {
			_ = os.Setenv("GOWORK", previous)
		} else {
			_ = os.Unsetenv("GOWORK")
		}
	}()
	target, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return destinationExists(fmt.Errorf("choose a new directory: %s", target))
	}
	// Generate outside the destination. A failed module download or compile
	// leaves neither a partial project nor a change to an existing directory.
	stage, err := os.MkdirTemp(filepath.Dir(target), ".hf-new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	root := filepath.Join(stage, "app")
	if err = hf.CreateProject(root, name, opts); err != nil {
		return diagnostic("invalid_project", "Could not create the project.", "Check the module name, preset, optional packages and exact framework version.", err)
	}
	hasComponents := opts.Preset == "service" || len(opts.With) > 0
	if opts.Version != "" {
		data, err := goOutput(root, "mod", "download", "-json", hf.Framework)
		if err != nil {
			return dependencyFailure(fmt.Errorf("download %s@%s: %w", hf.Framework, opts.Version, err))
		}
		if hasComponents {
			if err := checkStarterComponents(root, data); err != nil {
				return err
			}
		}
	}
	if hasComponents {
		// Resolve only the selected dependencies. The generated wired package
		// does not exist yet, so do not load the application main package here.
		if opts.Version == "" {
			if _, err = goOutput(filepath.Join(root, "framework"), "list", "-mod=mod", "-deps", "./..."); err != nil {
				return dependencyFailure(err)
			}
		}
		if _, err = goOutput(root, "list", "-mod=mod", "-deps", "./modules/..."); err != nil {
			return dependencyFailure(err)
		}
	}
	if opts.Version != "" {
		// Resolving an optional package missing in an old framework can make
		// go list -mod=mod select a different version. Never publish that tree.
		selected, err := goOutput(root, "list", "-mod=readonly", "-m", "-f", "{{.Version}}", hf.Framework)
		if err != nil {
			return dependencyFailure(err)
		}
		if strings.TrimSpace(string(selected)) != opts.Version {
			return diagnostic("framework_incompatible", "Preset unavailable in the pinned framework.", "Choose a compatible preset or framework version.", fmt.Errorf("preset unavailable in pinned framework %s", opts.Version))
		}
	}
	plan, err := compiler.Generate(root, false)
	if err != nil {
		return assemblyFailure(err)
	}
	if _, err = goOutput(root, "build", "-mod=readonly", "-buildvcs=false", "-o", filepath.Join(stage, "check"), "."); err != nil {
		return diagnostic("build_failed", "The generated project could not be compiled.", "Check Go settings and framework compatibility.", err)
	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return destinationExists(fmt.Errorf("destination changed: %s", target))
	}
	if err = os.Rename(root, target); err != nil {
		return err
	}
	return o.assembly(args[0], plan)
}

// Check the generated imports against the exact download before go list
// can resolve a missing component from a different release. Multiple HF
// revisions have used the same release label.
func checkStarterComponents(root string, data []byte) error {
	var mod struct{ Dir, Version string }
	if json.Unmarshal(data, &mod) != nil || !filepath.IsAbs(mod.Dir) {
		return dependencyFailure(errors.New("cannot locate the downloaded HF module"))
	}
	app, err := build.ImportDir(filepath.Join(root, "modules", "app"), 0)
	if err != nil {
		return err
	}
	for _, pkg := range app.Imports {
		if !strings.HasPrefix(pkg, hf.Framework+"/components/") {
			continue
		}
		dir := filepath.Join(mod.Dir, filepath.FromSlash(strings.TrimPrefix(pkg, hf.Framework+"/")))
		info, err := os.Stat(dir)
		if err != nil && !os.IsNotExist(err) {
			return dependencyFailure(err)
		}
		if err != nil || !info.IsDir() {
			const hint = "Choose a compatible version or omit --require to use the bundled runtime."
			return diagnostic("framework_incompatible", "The pinned framework lacks a required starter component.", hint,
				fmt.Errorf("pinned framework %s does not provide %s. %s", mod.Version, pkg, hint))
		}
	}
	return nil
}

//go:embed service.go.tmpl
var serviceTemplate string

//go:embed module.go.tmpl
var moduleTemplate string

//go:embed api.go.tmpl
var apiTemplate string

//go:embed rpc.go.tmpl
var rpcTemplate string

//go:embed rpcserver.go.tmpl
var rpcServerTemplate string

//go:embed job.go.tmpl
var jobTemplate string

//go:embed consumer.go.tmpl
var consumerTemplate string

//go:embed command.go.tmpl
var commandTemplate string

//go:embed middleware.go.tmpl
var middlewareTemplate string

//go:embed listener.go.tmpl
var listenerTemplate string

//go:embed request.go.tmpl
var requestTemplate string

//go:embed request_patch.go.tmpl
var patchRequestTemplate string

//go:embed aspect.go.tmpl
var aspectTemplate string

//go:embed registry.go.tmpl
var registryTemplate string

var validName = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")

func reservedModuleName(name string) bool {
	return token.Lookup(name).IsKeyword() || name == "main" || name == "internal" || name == "vendor" || name == "testdata"
}

type moduleScaffold struct {
	kind, root, pkg, source, note string
	patch                         bool
}

func planModule(args []string) (*moduleScaffold, error) {
	if len(args) < 2 {
		return nil, errors.New(usage)
	}
	kind, args := args[0], args[1:]
	var patch bool
	var pkg string
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		switch {
		case args[0] == "--patch" && kind == "request" && !patch:
			patch, args = true, args[1:]
		case args[0] == "--pkg":
			if len(args) < 2 || pkg != "" {
				return nil, errors.New("use --pkg PACKAGE once before the business name")
			}
			pkg, args = args[1], args[2:]
			if !validName.MatchString(pkg) || reservedModuleName(pkg) || pkg == "init" || module.CheckImportPath(pkg) != nil {
				return nil, fmt.Errorf("invalid --pkg %q: choose an importable lowercase Go package name", pkg)
			}
		default:
			return nil, fmt.Errorf("unexpected option %q for make %q", args[0], kind)
		}
	}
	if len(args) < 1 || len(args) > 2 {
		return nil, errors.New(usage)
	}
	name := args[0]
	// A command path is one quoted argument so the optional DIR remains
	// unambiguous. Validate each word before deriving its Go package name.
	words := []string{name}
	if kind == "command" {
		words = strings.Split(name, " ")
	}
	if reservedModuleName(name) || words[0] == "serve" {
		return nil, fmt.Errorf("invalid module name %q", name)
	}
	for _, word := range words {
		if !validName.MatchString(word) {
			return nil, fmt.Errorf("invalid module name %q", name)
		}
	}
	dir := "."
	if len(args) == 2 {
		dir = args[1]
		if dir == "--pkg" || (kind == "request" && dir == "--patch") {
			return nil, errors.New(usage)
		}
	}
	root := appRoot(dir)
	modules := filepath.Join(root, "modules")
	if fi, err := os.Lstat(modules); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("expected a modules directory in %s", root)
	}
	var tmpl, note string
	if pkg == "" {
		pkg = name
		if kind != "module" && kind != "api" {
			pkg = kind + "_" + strings.Join(words, "_")
		}
	}
	switch kind {
	case "service":
		if strings.Contains(name, "__") || strings.HasSuffix(name, "_") {
			return nil, fmt.Errorf("service %q requires a snake_case configuration key", name)
		}
		tmpl, note = serviceTemplate, "POST /services/"+name+", RPC /"+name+"/run, service "+name+" TEXT, job "+name+" ID TEXT"
	case "component":
		if strings.Contains(name, "__") || strings.HasSuffix(name, "_") {
			plan, err := compiler.Generate(root, true)
			if err != nil {
				return nil, err
			}
			if plan.UsesProfile() {
				return nil, fmt.Errorf("component %q requires a snake_case configuration key", name)
			}
		}
		tmpl, note = componentTemplate, "GET /components/"+name+"/{value}, component "+name+" VALUE"
	case "module":
		tmpl, note = moduleTemplate, fmt.Sprintf("GET /%s, command %s", name, name)
	case "api":
		tmpl, note = apiTemplate, fmt.Sprintf("/%s/v1, set HF_API_READER and HF_API_WRITER to enable access", name)
	case "rpc":
		tmpl, note = rpcTemplate, "/"+name+"/echo, rpc "+name+" ENDPOINT TEXT"
	case "job":
		tmpl, note = jobTemplate, "job "+name+" ID TEXT"
	case "consumer":
		tmpl, note = consumerTemplate, "consume "+name+" MESSAGE"
	case "command":
		tmpl, note = commandTemplate, name+" TEXT"
	case "middleware":
		tmpl, note = middlewareTemplate, "attach Wrap to a web.Route"
	case "listener":
		tmpl, note = listenerTemplate, "Handle subscribes to *Event"
	case "request":
		tmpl, note = requestTemplate, "call Bind with a request and an authorization policy"
		if patch {
			tmpl, note = patchRequestTemplate, "call Bind with an authorization policy and use Get for PATCH fields"
		}
	case "aspect":
		tmpl, note = aspectTemplate, "Service.Process wraps the private method with Normalize"
	default:
		return nil, errors.New(usage)
	}
	source := strings.NewReplacer("{{package}}", pkg, "{{name}}", name).Replace(tmpl)
	return &moduleScaffold{kind: kind, root: root, pkg: pkg, source: source, note: note, patch: patch}, nil
}

func makeModule(args []string) error {
	plan, err := planModule(args)
	if err != nil {
		return err
	}
	kind, root, pkg := plan.kind, plan.root, plan.pkg
	modules := filepath.Join(root, "modules")
	entry, err := createModule(modules, pkg, plan.source)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: choose another package with --pkg PACKAGE before the business name", err)
	}
	if err != nil {
		return err
	}

	// A newer CLI can target a pinned runtime that predates web.Optional.
	// Compile the request against that runtime before changing the assembly.
	if plan.patch {
		if _, err := goOutput(root, "build", "-mod=readonly", "-buildvcs=false", "./modules/"+pkg); err != nil {
			return errors.Join(fmt.Errorf("PATCH requests require web.Optional and web.Bind: %w", err), entry.rollback())
		}
	}

	// Resolve one missing transport at a time. A project may already
	// provide either or both services. Own only files created by this call.
	created := []moduleFile{entry}
	for {
		_, err = compiler.Generate(root, false)
		if err == nil {
			break
		}
		var missing *compiler.MissingBindingError
		var shared, source string
		if errors.As(err, &missing) {
			switch {
			case (kind == "service" || kind == "job" || kind == "consumer") && missing.Type == "*"+hf.Framework+"/queue.Registry":
				shared, source = "hfjobs", registryTemplate
			case (kind == "service" || kind == "rpc") && missing.Type == "*"+hf.Framework+"/rpc.Server":
				shared, source = "hfrpc", rpcServerTemplate
			}
		}
		if shared != "" {
			provider, createErr := createModule(modules, shared, source)
			if createErr == nil {
				created = append(created, provider)
				continue
			}
			if errors.Is(createErr, os.ErrExist) {
				if pkg == shared {
					createErr = fmt.Errorf("%w: shared provider needs this directory, choose another package with --pkg PACKAGE", createErr)
				} else {
					createErr = fmt.Errorf("%w: provide %s or free the shared provider directory", createErr, missing.Type)
				}
			}
			err = errors.Join(err, createErr)
		}
		for i := len(created) - 1; i >= 0; i-- {
			err = errors.Join(err, created[i].rollback())
		}
		return err
	}
	for _, file := range created[1:] {
		typ := "queue.Registry"
		if filepath.Base(filepath.Dir(file.path)) == "hfrpc" {
			typ = "rpc.Server"
		}
		fmt.Printf("created %s (shared %s)\n", file.path, typ)
	}
	fmt.Printf("created %s (%s)\n", entry.path, plan.note)
	return nil
}

type moduleFile struct {
	path    string
	content []byte
}

func createModule(modules, pkg, source string) (moduleFile, error) {
	data, err := format.Source([]byte(source))
	if err != nil {
		return moduleFile{}, err
	}
	dest := filepath.Join(modules, pkg)
	if err = os.Mkdir(dest, 0755); err != nil {
		return moduleFile{}, err
	}
	entry := moduleFile{filepath.Join(dest, "entry.go"), data}
	f, err := os.OpenFile(entry.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return moduleFile{}, errors.Join(err, os.Remove(dest))
	}
	n, err := f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		entry.content = data[:n]
		return moduleFile{}, errors.Join(err, entry.rollback())
	}
	return entry, nil
}

func (m moduleFile) rollback() error {
	if current, e := os.ReadFile(m.path); e == nil && bytes.Equal(current, m.content) {
		return errors.Join(os.Remove(m.path), os.Remove(filepath.Dir(m.path)))
	}
	return fmt.Errorf("check changed module %s", m.path)
}
