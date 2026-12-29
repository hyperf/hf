package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hyperf/hf/src/config"
	"github.com/hyperf/hf/src/internal/compiler"
)

const devUsage = "hf dev [--with NAME[,NAME...]]"

func parseDevRoles(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	if len(args) != 2 || args[0] != "--with" {
		return nil, errors.New("usage: " + devUsage)
	}
	roles := strings.Split(args[1], ",")
	for i, name := range roles {
		switch name {
		case "jobs run", "jobs work", "schedule", "worker":
		default:
			return nil, errors.New(`hf dev: --with accepts only "jobs run", "jobs work", schedule and worker`)
		}
		if slices.Contains(roles[:i], name) {
			return nil, fmt.Errorf("hf dev: duplicate command %q", name)
		}
	}
	return roles, nil
}

func checkDevRoles(commands []compiler.CommandHelp, roles []string) error {
	for _, name := range roles {
		if !slices.ContainsFunc(commands, func(c compiler.CommandHelp) bool { return c.Name == name }) {
			return fmt.Errorf("hf dev: application command %q is not registered", name)
		}
	}
	return nil
}

// Run inside the temporary compiler. Validate all selected commands before
// starting any of them, without running user constructors or command handlers.
func compileDev(root, output string, args []string) error {
	roles, err := parseDevRoles(args)
	if err != nil {
		return err
	}
	plan, err := compiler.Generate(root, false)
	if err != nil {
		return fmt.Errorf("hf dev: generate assembly: %w", err)
	}
	if err = checkDevRoles(plan.CommandHelp(), roles); err != nil {
		return err
	}
	usesAOP, err := checkBuildInputs(root)
	if err != nil {
		return err
	}
	if plan.UsesProfile() {
		values, err := config.LoadProfileWithComponents(nil, devConfigDir(root), os.Getenv("HF_ENV"), os.LookupEnv, plan.ComponentMounts()...)
		if err != nil {
			return err
		}
		if _, err = config.LoadRuntime(config.New(values), os.LookupEnv); err != nil {
			return err
		}
	}
	return buildExecutable(root, output, plan, usesAOP)
}

type devExit struct {
	name string
	err  error
}

// A build owns one temporary directory and one compiler. On success its
// directory moves to the group of processes running that executable.
type devGroup struct {
	dir        string
	done       chan devExit
	interrupts []chan os.Signal
	pending    int
}

func (g *devGroup) start(name string, run func(<-chan os.Signal) error) {
	if g.done == nil {
		g.done = make(chan devExit)
	}
	stop := make(chan os.Signal, 1)
	g.interrupts = append(g.interrupts, stop)
	g.pending++
	done := g.done
	go func() { done <- devExit{name, run(stop)} }()
}

// Signal all children before waiting so their graceful shutdown periods
// overlap. Wait for every process before deleting the executable it uses.
func stopDevGroups(sig os.Signal, groups ...*devGroup) error {
	for _, g := range groups {
		for _, stop := range g.interrupts {
			stop <- sig
		}
	}
	var err error
	for _, g := range groups {
		for g.pending > 0 {
			<-g.done
			g.pending--
		}
		if g.dir != "" {
			err = errors.Join(err, os.RemoveAll(g.dir))
		}
		*g = devGroup{}
	}
	return err
}

func (g *devGroup) build(root string, args []string) error {
	dir, err := applicationTemp(root)
	if err != nil {
		return err
	}
	g.dir = dir
	fmt.Fprintln(os.Stderr, "hf dev: building")
	g.start("compiler", func(stop <-chan os.Signal) error {
		_, err := compileApplication(root, dir, stop, append([]string{"dev"}, args...)...)
		return err
	})
	return nil
}

func (g *devGroup) launch(root string, roles []string) {
	exe := filepath.Join(g.dir, appFilename())
	for _, name := range append([]string{"serve"}, roles...) {
		g.start(name, func(stop <-chan os.Signal) error {
			cmd := exec.Command(exe, strings.Fields(name)...)
			cmd.Dir = root
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			// No child owns the terminal. Each gets its own signal group on Unix.
			err := waitApplication(cmd, stop)
			if cmd.ProcessState != nil && cmd.SysProcAttr != nil {
				signalApplication(cmd, os.Kill)
			}
			return err
		})
	}
}

func runDev(args []string) (err error) {
	roles, err := parseDevRoles(args)
	if err != nil {
		return err
	}
	root, err := discoveryRoot(".")
	if err != nil {
		return err
	}
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupts)
	last, err := devInputs(root)
	if err != nil {
		return err
	}

	var active, building devGroup
	var shutdown os.Signal = syscall.SIGTERM
	defer func() { err = errors.Join(err, stopDevGroups(shutdown, &active, &building)) }()
	if err = building.build(root, args); err != nil {
		return err
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	var dirty time.Time
	scan := func() error {
		current, err := devInputs(root)
		if err != nil {
			return err
		}
		if !maps.Equal(last, current) {
			last = current
			dirty = time.Now()
		}
		return nil
	}
	for {
		select {
		case shutdown = <-interrupts:
			return nil
		case exit := <-active.done:
			active.pending--
			if exit.err != nil {
				return fmt.Errorf("hf dev: %s stopped: %w", exit.name, exit.err)
			}
			return fmt.Errorf("hf dev: %s exited unexpectedly", exit.name)
		case <-ticker.C:
			if err := scan(); err != nil {
				return err
			}
			if building.dir == "" && !dirty.IsZero() && time.Since(dirty) >= 300*time.Millisecond {
				dirty = time.Time{}
				if err := building.build(root, args); err != nil {
					return err
				}
			}
		case candidate := <-building.done:
			building.pending--
			if candidate.err != nil {
				if active.dir == "" {
					return fmt.Errorf("hf dev: build failed: %w", candidate.err)
				}
				fmt.Fprintln(os.Stderr, "hf dev: build failed; previous application still running")
				if err := stopDevGroups(syscall.SIGTERM, &building); err != nil {
					return err
				}
				continue
			}
			// An edit during compilation invalidates the candidate. Do not switch
			// the running application to a mixture of source revisions.
			if err := scan(); err != nil {
				return err
			}
			if !dirty.IsZero() {
				if err := stopDevGroups(syscall.SIGTERM, &building); err != nil {
					return err
				}
				continue
			}
			if err := stopDevGroups(syscall.SIGTERM, &active); err != nil {
				return err
			}
			select {
			case shutdown = <-interrupts:
				return nil
			default:
			}
			active.dir = building.dir
			building = devGroup{}
			active.launch(root, roles)
		}
	}
}
