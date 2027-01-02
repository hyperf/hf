package main

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hyperf/hf/internal/aopcompiler"
	"golang.org/x/mod/modfile"
)

func runAOPInspect(args []string) error {
	if len(args) > 0 && args[0] == "check" {
		return runAOPCheck(os.Stdout, args[1:])
	}
	if len(args) > 0 && (args[0] == "sync" || args[0] == "clean") {
		mode := args[0]
		args = args[1:]
		if mode == "sync" && len(args) > 0 && args[0] == "--check" {
			mode = "check"
			args = args[1:]
		}
		if len(args) > 1 {
			return errors.New("usage: hf aop sync [--check] [PACKAGE] | hf aop clean [PACKAGE]")
		}
		pattern := "./..."
		if len(args) == 1 {
			pattern = args[0]
		}
		return aopcompiler.Sync("", pattern, mode, nil)
	}
	if len(args) > 0 && args[0] == "gen" {
		fs := flag.NewFlagSet("hf aop gen", flag.ContinueOnError)
		style := fs.String("style", "struct", "aspect style: struct or func")
		name := fs.String("name", "", "aspect name")
		dry := fs.Bool("dry-run", false, "preview without writing")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 || fs.NArg() > 2 {
			return errors.New(genUsage)
		}
		pattern := "."
		if fs.NArg() == 2 {
			pattern = fs.Arg(0)
		}
		out, err := aopcompiler.Generate(pattern, fs.Arg(fs.NArg()-1), *style, *name, *dry)
		if err != nil {
			return err
		}
		_, err = os.Stdout.WriteString(out)
		return err
	}
	const inspectUsage = "usage: hf aop <explain|preview|usages> [-from PATTERN] [PACKAGE] <target|aspect|annotation>"
	if len(args) < 2 {
		return errors.New(inspectUsage)
	}
	cmd := args[0]
	switch cmd {
	case "explain", "usages", "preview":
	default:
		return errors.New(inspectUsage)
	}
	fs := flag.NewFlagSet("hf aop "+cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	from := fs.String("from", "", "package pattern used to discover cross-package bindings")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n%s", err, inspectUsage)
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New(inspectUsage)
	}
	pattern := "./..."
	query := fs.Arg(0)
	if fs.NArg() == 2 {
		pattern, query = fs.Arg(0), fs.Arg(1)
		if pattern == "" || strings.HasPrefix(pattern, "-") {
			return errors.New(inspectUsage)
		}
	}
	if query == "" || strings.HasPrefix(query, "-") {
		return errors.New(inspectUsage)
	}
	out, err := aopcompiler.InspectFrom("", cmd, *from, pattern, query)
	if err != nil {
		return err
	}
	_, err = os.Stdout.WriteString(out)
	return err
}

type aopGoArgs struct {
	dir                string
	prefix             []string
	rest               []string
	selection          []string
	patterns           []string
	fileEnd            int
	profile, outputDir string
	profileArg         int
	profilePrefix      string
}

func parseAOPGoArgs(command string, args []string) (aopGoArgs, error) {
	p := splitAOPGoDir(args)
	test := command == "test"
	packagesDone := false
	for i := 0; i < len(p.rest); {
		arg := p.rest[i]
		if test && (arg == "-args" || arg == "--args" || arg == "--") {
			break
		}
		if arg == "--" || !isGoFlag(arg) {
			if packagesDone {
				break
			}
			if arg == "--" {
				i++
			}
			p.patterns = aopGoPatterns(command, p.rest[i:])
			i += len(p.patterns)
			if len(p.patterns) > 0 && strings.HasSuffix(p.patterns[0], ".go") {
				p.fileEnd = i
			}
			if !test {
				break
			}
			packagesDone = true
			continue
		}

		consumed, custom, err := p.readFlag(p.rest[i:], test)
		if err != nil {
			return aopGoArgs{}, err
		}
		i += consumed
		packagesDone = packagesDone || custom
	}
	if len(p.patterns) == 0 {
		p.patterns = []string{"."}
	}
	return p, nil
}

// Go processes -C before all other flags, including the ones HF injects.
func splitAOPGoDir(args []string) aopGoArgs {
	p := aopGoArgs{rest: args}
	if len(args) == 0 {
		return p
	}
	name, dir, inline := strings.Cut(args[0], "=")
	if name != "-C" && name != "--C" {
		return p
	}
	if inline {
		p.dir, p.prefix, p.rest = dir, args[:1], args[1:]
	} else if len(args) >= 2 {
		p.dir, p.prefix, p.rest = args[1], args[:2], args[2:]
	}
	return p
}

func aopGoPatterns(command string, args []string) []string {
	switch command {
	case "run":
		// A single package or consecutive Go files, then program arguments.
		if len(args) > 0 && !strings.HasSuffix(args[0], ".go") {
			return args[:1]
		}
		for i, arg := range args {
			if !strings.HasSuffix(arg, ".go") {
				return args[:i]
			}
		}
	case "test":
		for i, arg := range args {
			if isGoFlag(arg) {
				return args[:i]
			}
		}
	}
	return args
}

// Match cmd/go's flag boundary. A lone "-" can be a test flag's value,
// while "--" ends flag processing and cannot be consumed as that value.
func isGoFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	name := strings.TrimPrefix(arg[1:], "-")
	return arg == "--" || len(name) > 0 && name[0] != '-' && name[0] != '='
}

func (p *aopGoArgs) readFlag(args []string, test bool) (consumed int, custom bool, err error) {
	name, value, inline := strings.Cut(strings.TrimPrefix(args[0][1:], "-"), "=")
	takesValue, known := aopGoFlagArity(name)
	custom = test && !known
	if custom {
		// Like cmd/go, end the package list but keep looking for Go flags
		// after a possible value for this test binary flag.
		takesValue = len(args) > 1 && !isGoFlag(args[1])
	}
	consumed = 1
	if !inline && takesValue && len(args) > 1 {
		value, consumed = args[1], 2
	}
	if test {
		switch strings.TrimPrefix(name, "test.") {
		case "coverprofile":
			p.profile = value
			p.profileArg = len(p.rest) - len(args) + consumed
			p.profilePrefix = ""
			if inline {
				p.profilePrefix = strings.TrimSuffix(args[0], value)
			}
		case "outputdir":
			p.outputDir = value
		}
	}
	switch name {
	case "overlay":
		return 0, false, errors.New("hf go: -overlay is unsupported for AOP analysis")
	case "toolexec":
		return 0, false, errors.New("conflicting -toolexec flag")
	case "tags", "mod", "modfile":
		p.selection = append(p.selection, "-"+name+"="+value)
	case "race", "asan", "msan":
		p.selection = append(p.selection, args[0])
	}
	return consumed, custom, nil
}

// Only flags forwarded to the test binary accept a test. prefix.
// See cmd/go/internal/work.AddBuildFlags and cmd/go/internal/test/flagdefs.go.
func aopGoFlagArity(name string) (takesValue, known bool) {
	switch name {
	case "tags", "mod", "modfile", "exec", "gcflags", "ldflags", "asmflags", "p", "o", "pgo", "buildmode",
		"compiler", "pkgdir", "gccgoflags", "covermode", "coverpkg", "vet", "C", "installsuffix",
		"debug-actiongraph", "debug-runtime-trace", "debug-trace":
		return true, true
	case "a", "n", "x", "work", "buildvcs", "linkshared", "modcacherw", "trimpath", "cover", "c", "json", "race", "asan", "msan":
		return false, true
	}
	switch strings.TrimPrefix(name, "test.") {
	case "run", "skip", "bench", "benchtime", "count", "cpu", "parallel", "timeout", "list", "shuffle",
		"fuzz", "fuzztime", "fuzzminimizetime", "outputdir", "blockprofile", "blockprofilerate", "coverprofile",
		"cpuprofile", "memprofile", "memprofilerate", "mutexprofile", "mutexprofilefraction", "trace":
		return true, true
	case "v", "benchmem", "artifacts", "failfast", "fullpath", "short":
		return false, true
	}
	return false, false
}

func runAOPGo(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: hf go <build|run|test> [ARG...]")
	}
	switch args[0] {
	case "build", "run", "test":
	default:
		return errors.New("usage: hf go <build|run|test> [ARG...]")
	}
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
		return forwardTool("go", args)
	}
	annotate := len(args) > 1 && args[1] == "--aop-annotate"
	if annotate {
		args = append([]string{args[0]}, args[2:]...)
	}
	parsed, err := parseAOPGoArgs(args[0], args[1:])
	if err != nil {
		return err
	}
	// go -C changes directory before resolving overlay keys. Use the
	// same physical path for the preliminary go list, even through symlinks.
	if parsed.dir != "" {
		parsed.dir, err = filepath.EvalSymlinks(parsed.dir)
		if err != nil {
			return err
		}
	}
	o, err := aopcompiler.BuildOverlay(parsed.dir, parsed.selection, parsed.patterns, args[0] == "test")
	if err != nil {
		return err
	}
	defer o.Close()
	if o.HasToolExec {
		return errors.New("GOFLAGS already selects a tool proxy")
	}
	selection, err := o.Flags(parsed.selection)
	if err != nil {
		return err
	}
	flag, err := aopToolexecFlag(o, selection)
	if err != nil {
		return err
	}
	if annotate {
		// Snapshots describe production sources across the module. A test or
		// single-command overlay may add or omit bindings.
		if err := aopcompiler.Sync(parsed.dir, "./...", "sync", parsed.selection); err != nil {
			return err
		}
	}
	cmdArgs := make([]string, 0, 2+len(parsed.prefix)+len(parsed.rest)+len(o.NamedFiles))
	cmdArgs = append(cmdArgs, args[0])
	cmdArgs = append(cmdArgs, parsed.prefix...)
	cmdArgs = append(cmdArgs, flag)
	cmdArgs = append(cmdArgs, selection[len(parsed.selection):]...)
	var publish func() error
	if args[0] == "test" {
		var tmp string
		tmp, publish = o.CoverProfile(parsed.dir, parsed.profile, parsed.outputDir)
		if tmp != "" {
			if parsed.profileArg == 0 {
				cmdArgs = append(cmdArgs, "-coverprofile="+tmp)
			} else {
				parsed.rest = slices.Clone(parsed.rest)
				parsed.rest[parsed.profileArg-1] = parsed.profilePrefix + tmp
			}
		}
	}
	cmdArgs = append(cmdArgs, parsed.rest[:parsed.fileEnd]...)
	cmdArgs = append(cmdArgs, o.NamedFiles...)
	cmdArgs = append(cmdArgs, parsed.rest[parsed.fileEnd:]...)
	if err := forwardTool("go", cmdArgs); err != nil {
		return err
	}
	if publish != nil {
		return publish()
	}
	return nil
}

func runAOPTool(args []string) error {
	if len(args) < 5 {
		return errors.New("invalid internal aop-tool invocation")
	}
	for i := 3; i < len(args)-1; i++ {
		if args[i] == "--" {
			return aopProxy(args[0], args[1], args[2], args[i+1], args[i+2:], args[3:i])
		}
	}
	return errors.New("invalid internal aop-tool invocation")
}

func aopToolexecFlag(o *aopcompiler.Overlay, flags []string) (string, error) {
	if testing.Testing() {
		return "", errors.New("hf aop weaving requires running the compiled hf binary")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(exe, "\r\n\"") {
		return "", fmt.Errorf("executable path contains invalid characters: %q", exe)
	}
	// go env GOMOD locates the invoking module even when the build selects
	// only named files or dependencies and go list reports no main package.
	if o.Root == "" {
		return "", errors.New("run inside a Go module")
	}
	data, err := os.ReadFile(o.ModFile)
	if err != nil {
		return "", err
	}
	module := modfile.ModulePath(data)
	if module == "" || strings.ContainsAny(module+o.Root+o.ModFile, "\r\n\"") {
		return "", errors.New("invalid Go module path or directory")
	}
	var b strings.Builder
	fmt.Fprintf(&b, `-toolexec="%s" aop-tool "%s" "%s" "%s"`, exe, module, o.Root, o.ModFile)
	var proxy []string
	for _, path := range o.DependencyPaths(module) {
		proxy = append(proxy, "-dependency="+path)
	}
	for _, target := range o.Targets() {
		proxy = append(proxy, "-target="+target)
	}
	for _, option := range append(proxy, flags...) {
		if strings.ContainsAny(option, "\r\n\"") {
			return "", fmt.Errorf("invalid build option %q", option)
		}
		fmt.Fprintf(&b, ` "%s"`, option)
	}
	b.WriteString(" --")
	return b.String(), nil
}

func forwardTool(tool string, args []string) error {
	cmd := exec.Command(tool, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if e, ok := errors.AsType[*exec.ExitError](err); ok {
			return applicationExit(e.ExitCode())
		}
		return err
	}
	return nil
}

func aopProxy(module, root, modFile, tool string, args, flags []string) error {
	// Keep proxy-only options out of the nested go list commands.
	var dependencies []string
	for len(flags) > 0 && strings.HasPrefix(flags[0], "-dependency=") {
		dependencies = append(dependencies, strings.TrimPrefix(flags[0], "-dependency="))
		flags = flags[1:]
	}
	var targets []string
	for len(flags) > 0 && strings.HasPrefix(flags[0], "-target=") {
		targets = append(targets, strings.TrimPrefix(flags[0], "-target="))
		flags = flags[1:]
	}
	name := strings.TrimSuffix(filepath.Base(tool), ".exe")
	if name == "cover" {
		files, err := aopcompiler.OverlayFiles(flags)
		if err != nil {
			return err
		}
		for i, arg := range args {
			if file := files[arg]; file != "" {
				args[i] = file
			}
		}
	}
	if name != "compile" {
		return forwardTool(tool, args)
	}
	if len(args) == 1 && args[0] == "-V=full" {
		return aopCompilerVersion(module, root, modFile, tool, dependencies)
	}
	path, variant, _ := strings.Cut(os.Getenv("TOOLEXEC_IMPORTPATH"), " [")
	compile := func(updated []string) error { return forwardTool(tool, updated) }
	// An external test belongs to the package under test. A real package
	// whose import path ends in _test keeps its own module and bindings.
	base := path
	if tested, ok := strings.CutSuffix(variant, ".test]"); ok && path == tested+"_test" {
		base = tested
	} else if slices.Contains(targets, path) {
		return aopcompiler.CompileExternal(path, module, root, args, compile, flags...)
	}
	local := base == "command-line-arguments" || base == module || strings.HasPrefix(base, module+"/")
	if !local || slices.Contains(dependencies, base) {
		return aopcompiler.CompileDependency(args, compile, flags...)
	}
	return aopcompiler.Compile(path, root, args, compile, flags...)
}

// The compiler identity is shared by every package, including the standard
// library. cmd/go already hashes each binding overlay as a target source file.
func aopCompilerVersion(module, root, modFile, tool string, dependencies []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	// Identical sources can belong to different modules under -trimpath,
	// including explicit file lists named command-line-arguments.
	for _, path := range dependencies {
		if _, err := fmt.Fprintf(h, "\x00dependency:%d:%s\n", len(path), path); err != nil {
			return err
		}
	}
	if err := aopcompiler.HashModuleScope(h, module, root, modFile); err != nil {
		return err
	}
	cmd := exec.Command(tool, "-V=full")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	fmt.Printf("%s hf-aop=%x module=%s\n", strings.TrimSpace(string(out)), h.Sum(nil), module)
	return nil
}

// checkAOP validates compile-time AOP bindings including active cross-package targets.
func (out *projectOutput) checkAOP(dir string) (bool, error) {
	const pattern = "./..."
	o, err := aopcompiler.NewOverlay(dir, nil, pattern)
	if err != nil {
		return false, err
	}
	defer o.Close()
	if !o.UsesAOP {
		return false, nil
	}
	flags, err := o.Flags(nil)
	if err != nil {
		return false, err
	}
	return true, o.Check(dir, flags, pattern)
}
