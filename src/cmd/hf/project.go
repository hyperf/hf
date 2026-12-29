package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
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

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/config"
	"github.com/hyperf/hf/src/internal/compiler"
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
	info, err := goOutput(dir, "list", "-m", "-json", bundle.Framework)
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
	fmt.Fprintln(o.text, "framework", bundle.Framework, mode)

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
	if plan.UsesProfile() {
		path := os.Getenv("HF_CONFIG_DIR")
		if path == "" {
			path = filepath.Join(dir, "config")
		}
		values, err = config.LoadProfileWithComponents(nil, path, os.Getenv("HF_ENV"), os.LookupEnv, plan.ComponentMounts()...)
		if err != nil {
			return diagnostic("invalid_configuration", "Profile validation failed.", "Check HF_ENV, HF_CONFIG_DIR and the selected JSON files.", err)
		}
		fmt.Fprintln(o.text, "profile files OK")
	}
	if _, err = config.LoadRuntime(config.New(values), os.LookupEnv); err != nil {
		return diagnostic("invalid_configuration", "Runtime configuration is invalid.", "Check the HTTP and shutdown settings and their environment overrides.", err)
	}
	o.data = struct {
		assemblyResult
		HFVersion      string `json:"hf_version"`
		Framework      string `json:"framework"`
		ProfileChecked bool   `json:"profile_checked"`
	}{assemblyResult{dir, len(plan.Entries), len(plan.Construction)}, cliVersion(), mode, plan.UsesProfile()}
	fmt.Fprintln(o.text, "runtime environment OK")
	_, err = fmt.Fprintf(o.text, "assembly OK (%d declarations, %d constructors)\n", len(plan.Entries), len(plan.Construction))
	return err
}

func (o *projectOutput) newProject(args []string) error {
	var opts bundle.ProjectOptions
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
	if err = bundle.CreateProject(root, name, opts); err != nil {
		return diagnostic("invalid_project", "Could not create the project.", "Check the module name, preset, optional packages and exact framework version.", err)
	}
	if opts.Version != "" {
		if _, err = goOutput(root, "mod", "download", bundle.Framework); err != nil {
			return dependencyFailure(err)
		}
	}
	if opts.Preset == "service" || len(opts.With) > 0 {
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
		selected, err := goOutput(root, "list", "-mod=readonly", "-m", "-f", "{{.Version}}", bundle.Framework)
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

//go:embed aspect.go.tmpl
var aspectTemplate string

//go:embed registry.go.tmpl
var registryTemplate string

var validName = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")

func makeModule(args []string) error {
	if len(args) < 2 || len(args) > 3 {
		return errors.New(usage)
	}
	kind, name := args[0], args[1]
	// A command path is one quoted argument so the optional DIR remains
	// unambiguous. Validate each word before deriving its Go package name.
	words := []string{name}
	if kind == "command" {
		words = strings.Split(name, " ")
	}
	if token.Lookup(name).IsKeyword() || name == "main" || name == "internal" || name == "vendor" || name == "testdata" || words[0] == "serve" {
		return fmt.Errorf("invalid module name %q", name)
	}
	for _, word := range words {
		if !validName.MatchString(word) {
			return fmt.Errorf("invalid module name %q", name)
		}
	}
	dir := "."
	if len(args) == 3 {
		dir = args[2]
	}
	root := appRoot(dir)
	modules := filepath.Join(root, "modules")
	if fi, err := os.Lstat(modules); err != nil || !fi.IsDir() {
		return fmt.Errorf("expected a modules directory in %s", root)
	}
	var tmpl, note string
	pkg := name
	switch kind {
	case "service":
		if strings.Contains(name, "__") || strings.HasSuffix(name, "_") {
			return fmt.Errorf("service %q requires a snake_case configuration key", name)
		}
		pkg, tmpl, note = "service_"+name, serviceTemplate, "POST /services/"+name+", RPC /"+name+"/run, service "+name+" TEXT, job "+name+" ID TEXT"
	case "component":
		if strings.Contains(name, "__") || strings.HasSuffix(name, "_") {
			plan, err := compiler.Generate(root, true)
			if err != nil {
				return err
			}
			if plan.UsesProfile() {
				return fmt.Errorf("component %q requires a snake_case configuration key", name)
			}
		}
		pkg, tmpl, note = "component_"+name, componentTemplate, "GET /components/"+name+"/{value}, component "+name+" VALUE"
	case "module":
		tmpl, note = moduleTemplate, fmt.Sprintf("GET /%s, command %s", name, name)
	case "api":
		tmpl, note = apiTemplate, fmt.Sprintf("/%s/v1, set HF_API_READER and HF_API_WRITER to enable access", name)
	case "rpc":
		pkg, tmpl, note = kind+"_"+name, rpcTemplate, "/"+name+"/echo, rpc "+name+" ENDPOINT TEXT"
	case "job":
		pkg, tmpl, note = kind+"_"+name, jobTemplate, "job "+name+" ID TEXT"
	case "consumer":
		pkg, tmpl, note = kind+"_"+name, consumerTemplate, "consume "+name+" MESSAGE"
	case "command":
		pkg = kind + "_" + strings.Join(words, "_")
		tmpl, note = strings.ReplaceAll(commandTemplate, "{{package}}", pkg), name+" TEXT"
	case "middleware":
		pkg, tmpl, note = kind+"_"+name, middlewareTemplate, "attach Wrap to a web.Route"
	case "listener":
		pkg, tmpl, note = kind+"_"+name, listenerTemplate, "Handle subscribes to *Event"
	case "request":
		pkg, tmpl, note = kind+"_"+name, requestTemplate, "call Bind with a request and an authorization policy"
	case "aspect":
		pkg, tmpl, note = kind+"_"+name, aspectTemplate, "Service.Process wraps the private method with Normalize"
	default:
		return errors.New(usage)
	}
	entry, err := createModule(modules, pkg, strings.ReplaceAll(tmpl, "{{name}}", name))
	if err != nil {
		return err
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
			case (kind == "service" || kind == "job" || kind == "consumer") && missing.Type == "*"+bundle.Framework+"/src/queue.Registry":
				shared, source = "hfjobs", registryTemplate
			case (kind == "service" || kind == "rpc") && missing.Type == "*"+bundle.Framework+"/src/rpc.Server":
				shared, source = "hfrpc", rpcServerTemplate
			}
		}
		if shared != "" {
			provider, createErr := createModule(modules, shared, source)
			if createErr == nil {
				created = append(created, provider)
				continue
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
	fmt.Printf("created %s (%s)\n", entry.path, note)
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
