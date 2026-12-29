package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/hyperf/hf/src/internal/compiler"
	"github.com/hyperf/hf/src/process"
	"github.com/hyperf/hf/src/watcher"
	"github.com/hyperf/hf/src/weaving"
)

func run(args []string) error {
	// A DSN supplied for introspection must never propagate to Go, project
	// commands, or the application launched by watch. The probe uses stdin.
	dsn, provided := os.LookupEnv(schemaDSN)
	if provided {
		if err := os.Unsetenv(schemaDSN); err != nil {
			return err
		}
		defer os.Setenv(schemaDSN, dsn)
	}
	if len(args) == 0 {
		return writeHelp(os.Stdout, nil)
	}
	if hfIsHelp(args[0]) {
		if len(args) == 1 {
			return writeHelp(os.Stdout, nil)
		}
		if len(args) == 2 && args[1] == "--json" {
			return listTools(os.Stdout, args[1:])
		}
		return errors.New(usage)
	}
	// Only intercept exact command paths. Arguments of hf run, hf go and
	// hf watch belong to the child, including literal help flags.
	if len(args) > 1 && args[0] != "run" && hfIsHelp(args[len(args)-1]) {
		if command := args[:len(args)-1]; toolHelpPath(command) {
			return writeHelp(os.Stdout, command)
		}
	}
	switch args[0] {
	case "aop-tool":
		return runAOPTool(args[1:])
	case "aop":
		return runAOPInspect(args[1:])
	case "go":
		return runAOPGo(args[1:])
	case "help":
		return writeHelp(os.Stdout, args[1:])
	case "list":
		if len(args) > 1 && args[1] == "--app" {
			return listApplication(os.Stdout, args[2:])
		}
		return listTools(os.Stdout, args[1:])
	case "describe":
		return describe(args[1:])
	case "version", "--version":
		if len(args) == 2 && args[1] == "--json" {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"application": "hf", "version": cliVersion(), "go_version": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH})
		}
		if len(args) != 1 {
			return errors.New(usage)
		}
		fmt.Println(versionString())
		return nil
	case "skills":
		return skillCommand(args[1:])
	case "update":
		return update(args[1:])
	case "upgrade":
		return preview("upgrade", args[1:])
	case "run":
		return runApplication(args[1:])
	case "dev":
		return runDev(args[1:])
	case "serve":
		if len(args) > 2 {
			return errors.New("usage: hf serve [address]")
		}
		return runApplication(args)
	case "build":
		return buildProject(args[1:])
	case "new":
		return projectCommand("new", args[1:], (*projectOutput).newProject)
	case "check", "doctor":
		return projectCommand(args[0], args[1:], (*projectOutput).checkProject)
	case "component":
		return component(args[1:])
	case "explain":
		return explain(args[1:])
	case "make":
		if len(args) > 2 && args[1] == "migration" && args[2] == "--from-db" {
			return migrationFromMySQL(args[3:], dsn)
		}
		if len(args) > 2 && args[1] == "model" && args[2] == "--from-db" {
			return fromMySQL(args[3:], dsn)
		}
		if len(args) > 1 && (args[1] == "model" || args[1] == "migration") {
			return makeSchema(args[1:])
		}
		return makeModule(args[1:])
	}
	if args[0] == "watch" {
		if len(args) < 4 || args[2] != "--" {
			return errors.New(usage)
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err := watcher.Run(ctx, watcher.Config{Root: args[1], Interval: 300 * time.Millisecond, Debounce: 500 * time.Millisecond, Child: process.Config{Path: args[3], Args: args[4:], Stdout: os.Stdout, Stderr: os.Stderr}})
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	dir := "."
	if len(args) > 1 {
		dir = args[1]
	}
	if len(args) > 2 {
		return errors.New(usage)
	}
	check := false
	switch args[0] {
	case "generate":
	case "inspect":
		check = true
	case "weave", "weave-check":
		return weaving.Generate(dir, args[0] == "weave-check")
	default:
		return errors.New(usage)
	}
	dir = appRoot(dir)
	p, err := compiler.Generate(dir, check)
	if err != nil {
		return err
	}
	if args[0] == "inspect" {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		return e.Encode(p)
	}
	fmt.Printf("%s: %d declarations, %d constructors\n", dir, len(p.Entries), len(p.Construction))
	return nil
}
func main() {
	var err error
	if len(os.Args) >= 2 && os.Args[0] == compilerArg0 {
		err = compileHere(os.Args[1], os.Args[2:])
	} else {
		err = run(os.Args[1:])
	}
	if err != nil {
		if code, ok := errors.AsType[applicationExit](err); ok {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
