// These types and helpers are shared by hf and the virtual application source.
// Keep this file self-contained and standard-library-only. All package-level
// names carry an hf prefix to avoid collisions with the project's main package.
package main

import (
	hfjson "encoding/json"
	hffmt "fmt"
	hfio "io"
	hfos "os"
	hfpath "path"
	hffilepath "path/filepath"
	hfruntime "runtime"
	hfdebug "runtime/debug"
	hfslices "slices"
	hfstrings "strings"
	hfunicode "unicode"
)

type hfCommand struct {
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
	Usage   string `json:"usage"`
	Example string `json:"example,omitempty"`
	Builtin bool   `json:"-"`
}

type hfRoute struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type hfQuery struct {
	Commands []hfCommand `json:"commands"`
	Routes   []hfRoute   `json:"-"`
}

type hfRouteFilter struct {
	method, path string
	json         bool
}

func hfPrintable(fields ...string) bool {
	for _, field := range fields {
		for _, r := range field {
			if !hfunicode.IsPrint(r) {
				return false
			}
		}
	}
	return true
}

// Both front ends accept exactly the same filters. Only the source tool can
// take a trailing project directory or display handler and location details.
func (o *hfRouteFilter) parse(args []string, routes bool, dir *string) bool {
	for len(args) != 0 {
		key, value, set := hfstrings.Cut(args[0], "=")
		switch key {
		case "--method", "--path":
			if !set && len(args) >= 2 {
				args = args[1:]
				value = args[0]
			}
			if !routes || value == "" || !hfPrintable(value) {
				return false
			}
			if key == "--method" {
				if o.method != "" || hfstrings.HasPrefix(value, "-") || hfstrings.ContainsAny(value, " */") {
					return false
				}
				o.method = hfstrings.ToUpper(value)
			} else {
				if o.path != "" || !hfstrings.HasPrefix(value, "/") || hfstrings.ContainsAny(value, " []?#") {
					return false
				}
				o.path = value
			}
		case "--json":
			if set || o.json {
				return false
			}
			o.json = true
		default:
			if dir == nil || len(args) != 1 || args[0] == "" || hfstrings.HasPrefix(args[0], "-") {
				return false
			}
			*dir = args[0]
		}
		args = args[1:]
	}
	return true
}

func (o hfRouteFilter) matches(method, route string) bool {
	prefix := hfstrings.TrimSuffix(o.path, "/")
	return (o.method == "" || o.method == method) && (route == prefix || hfstrings.HasPrefix(route, prefix+"/"))
}

func hfIsHelp(arg string) bool { return arg == "-h" || arg == "--help" }

func (q hfQuery) list(out hfio.Writer, asJSON bool) error {
	if asJSON {
		return hfjson.NewEncoder(out).Encode(q)
	}
	for _, c := range q.Commands {
		line := c.Usage
		if c.Summary != "" {
			line = hffmt.Sprintf("%-24s  %s", line, c.Summary)
		}
		if _, err := hffmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func (q hfQuery) help(out hfio.Writer, app, name string) error {
	if name == "" {
		hffmt.Fprintf(out, "Usage:\n  %s [serve [address]]\n  %s COMMAND [ARG...]\n  %s --help [--json]\n\nCommands:\n", app, app, app)
		if err := q.list(out, false); err != nil {
			return err
		}
		_, err := hffmt.Fprintf(out, "\nRun %s COMMAND --help or %s COMMAND -h for details.\n", app, app)
		return err
	}
	var group hfQuery
	for _, c := range q.Commands {
		if hfstrings.HasPrefix(c.Name, name+" ") {
			group.Commands = append(group.Commands, c)
		}
		if c.Name != name {
			continue
		}
		var text hfstrings.Builder
		if c.Summary != "" {
			hffmt.Fprintln(&text, c.Summary)
			hffmt.Fprintln(&text)
		}
		hffmt.Fprintln(&text, "Usage:", app, c.Usage)
		if c.Name == "serve" {
			hffmt.Fprintln(&text, "Address precedence: explicit host:port, HF_HTTP_ADDR, http.addr, then 127.0.0.1:19503.")
		}
		if c.Example != "" {
			hffmt.Fprintln(&text, "Example:", app, c.Example)
		}
		if !c.Builtin {
			hffmt.Fprintf(&text, "\nPass a literal help flag: %s %s -- --help or %s %s -- -h\n", app, c.Name, app, c.Name)
		}
		_, err := hfio.WriteString(out, text.String())
		return err
	}
	if len(group.Commands) > 0 {
		return group.list(out, false)
	}
	return hffmt.Errorf("unknown command %q\nRun %s --help to list commands.", name, app)
}

type hfBuildVersion struct {
	Application string `json:"application"`
	Version     string `json:"version"`
	Commit      string `json:"commit"`
	Framework   string `json:"hf_framework"`
	CLI         string `json:"hf_cli"`
	Go          string `json:"go_version"`
	Platform    string `json:"platform"`
}

func (v hfBuildVersion) print(out hfio.Writer, asJSON bool) error {
	v.Go, v.Platform = hfruntime.Version(), hfruntime.GOOS+"/"+hfruntime.GOARCH
	v.Application, v.Framework = hffilepath.Base(hfos.Args[0]), "unknown"
	if info, ok := hfdebug.ReadBuildInfo(); ok {
		if info.Main.Path != "" {
			v.Application = hfpath.Base(info.Main.Path)
		}
		for _, dep := range info.Deps {
			if dep.Path != "github.com/hyperf/hf" {
				continue
			}
			if dep.Replace != nil {
				dep = dep.Replace
				v.Framework = "local"
			}
			if dep.Version != "" && dep.Version != "(devel)" {
				v.Framework = dep.Version
			}
			break
		}
	}
	if asJSON {
		return hfjson.NewEncoder(out).Encode(v)
	}
	_, err := hffmt.Fprintf(out, "Application: %s\nVersion: %s\nCommit: %s\nHF Framework: %s\nHF CLI: %s\nGo: %s\nPlatform: %s\n",
		v.Application, v.Version, v.Commit, v.Framework, v.CLI, v.Go, v.Platform)
	return err
}

// Match whole words, never split a business argument containing spaces.
func (q hfQuery) match(args []string) (hfCommand, []string) {
	var best hfCommand
	used := 0
	for _, c := range q.Commands {
		words := hfstrings.Split(c.Name, " ")
		if len(words) > used && len(words) <= len(args) && hfslices.Equal(words, args[:len(words)]) {
			best, used = c, len(words)
		}
	}
	return best, args[used:]
}

// A non-nil argv continues to main. Only exact help requests intercept business
// arguments. The kernel owns normal execution, including the -- separator.
func (q hfQuery) dispatch(out hfio.Writer, argv []string, version hfBuildVersion, legacy bool) ([]string, error) {
	app, args := hffilepath.Base(argv[0]), argv[1:]
	if len(args) == 0 {
		return argv, nil
	}
	c, rest := q.match(args)
	switch {
	case hfIsHelp(args[0]):
		c, rest = hfCommand{Name: "help", Usage: "--help [--json]", Builtin: true}, args[1:]
		if len(rest) == 0 {
			return nil, q.help(out, app, "")
		}
		if len(rest) == 1 && rest[0] == "--json" {
			return nil, q.list(out, true)
		}
		return nil, hffmt.Errorf("Usage: %s %s", app, c.Usage)
	case args[0] == "--version":
		c, rest = hfCommand{Name: "version", Usage: "--version [--json]", Builtin: true}, args[1:]
	case len(rest) == 1 && hfIsHelp(rest[0]):
		return nil, q.help(out, app, c.Name)
	case c.Name == "" && hfIsHelp(args[len(args)-1]) && !hfslices.Contains(args, "--"):
		return nil, q.help(out, app, hfstrings.Join(args[:len(args)-1], " "))
	case !c.Builtin:
		if legacy && c.Name != "" {
			if len(rest) > 0 && rest[0] == "--" {
				rest = rest[1:]
			}
			argv = append([]string{argv[0], c.Name}, rest...)
		}
		return argv, nil
	}

	asJSON := len(rest) == 1 && rest[0] == "--json"
	switch c.Name {
	case "serve":
		return argv, nil
	case "help":
		if asJSON {
			return nil, q.list(out, true)
		}
		return nil, q.help(out, app, hfstrings.Join(rest, " "))
	case "list":
		if len(rest) == 0 || asJSON {
			return nil, q.list(out, asJSON)
		}
	case "version":
		if len(rest) == 0 || asJSON {
			return nil, version.print(out, asJSON)
		}
	case "describe routes":
		var filter hfRouteFilter
		if filter.parse(rest, true, nil) {
			rows := make([]hfRoute, 0, len(q.Routes))
			for _, r := range q.Routes {
				if filter.matches(r.Method, r.Path) {
					rows = append(rows, r)
				}
			}
			if filter.json {
				return nil, hfjson.NewEncoder(out).Encode(rows)
			}
			for _, r := range rows {
				if _, err := hffmt.Fprintln(out, r.Method, r.Path); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
	}
	return nil, hffmt.Errorf("Usage: %s %s", app, c.Usage)
}
