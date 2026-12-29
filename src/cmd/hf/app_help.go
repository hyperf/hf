package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/hyperf/hf/src/internal/compiler"
)

//go:embed app_help.go.tmpl
var appHelpSource string

const appHelpFile = "000_hf_app_help.go"

//go:embed app_query.go
var appQuerySource string

type appHelp struct {
	hfQuery
	hfBuildVersion
	Legacy bool
}

func applicationHelp(plan *compiler.Plan) (appHelp, error) {
	h := appHelp{Legacy: !plan.SupportsCommandPaths()}
	declared := plan.CommandHelp()
	for _, c := range declared {
		if c.Usage == "" {
			c.Usage = c.Name + " [ARG...]"
		}
		h.Commands = append(h.Commands, hfCommand{c.Name, c.Summary, c.Usage, c.Example, false})
	}
	// A project can own a whole argument namespace (e.g. "describe") or
	// just one leaf. Never steal calls that would reach its handler.
	for _, c := range []hfCommand{
		{Name: "describe routes", Summary: "List declared HTTP routes without starting the application.", Usage: "describe routes [--method METHOD] [--path PREFIX] [--json]"},
		{Name: "help", Summary: "Show application or command help.", Usage: "help [COMMAND ... | --json]"},
		{Name: "list", Summary: "List application commands.", Usage: "list [--json]"},
		{Name: "version", Summary: "Show application and build versions.", Usage: "version [--json]"},
	} {
		if slices.ContainsFunc(declared, func(d compiler.CommandHelp) bool {
			return d.Name == c.Name || strings.HasPrefix(c.Name, d.Name+" ")
		}) {
			continue
		}
		if c.Name == "describe routes" {
			routes, err := declaredRoutes(plan)
			if err != nil {
				return appHelp{}, err
			}
			for _, r := range routes {
				h.Routes = append(h.Routes, hfRoute{r.Method, r.Path})
			}
		}
		c.Builtin = true
		h.Commands = append(h.Commands, c)
	}
	slices.SortFunc(h.Commands, func(a, b hfCommand) int { return strings.Compare(a.Name, b.Name) })
	h.Commands = slices.Insert(h.Commands, 0, hfCommand{
		Name: "serve", Summary: "Start the HTTP server (default with no arguments).",
		Usage: "serve [address]", Example: "serve 127.0.0.1:9501", Builtin: true,
	})
	return h, nil
}

// Accept only explicitly supplied, public release identifiers. Never read
// runtime configuration, VCS state or the full build environment into the app.
func releaseID(key string) (string, error) {
	value := os.Getenv(key)
	if value == "" {
		return "unknown", nil
	}
	if len(value) > 128 || strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._+-", r))
	}) >= 0 {
		return "", fmt.Errorf("hf build: invalid %s (expected up to 128 letters, digits or ._+-)", key)
	}
	return value, nil
}

// Add one virtual source file to package main. Keep both the backing file and
// the overlay out of the application, including its embed patterns and dist.
func buildExecutable(root, output string, plan *compiler.Plan, usesAOP bool) error {
	help, err := applicationHelp(plan)
	if err != nil {
		return err
	}
	help.CLI = cliVersion()
	if help.Version, err = releaseID("HF_APP_VERSION"); err != nil {
		return err
	}
	if help.Commit, err = releaseID("HF_APP_COMMIT"); err != nil {
		return err
	}
	virtual := filepath.Join(root, appHelpFile)
	if _, err := os.Lstat(virtual); err == nil {
		return fmt.Errorf("hf build: refusing to shadow %s", virtual)
	} else if !os.IsNotExist(err) {
		return err
	}
	// An explicit build flag would silently replace the user's overlay or
	// toolexec and compile different sources than the assembly check inspected.
	flags, err := goOutput(root, "env", "GOFLAGS")
	if err != nil {
		return err
	}
	for _, flag := range strings.Fields(string(flags)) {
		trimmed := strings.TrimLeft(flag, "'\"-")
		if strings.HasPrefix(trimmed, "overlay=") {
			return errors.New("hf build: cannot combine GOFLAGS -overlay with application help")
		}
		if usesAOP && (trimmed == "toolexec" || strings.HasPrefix(trimmed, "toolexec=")) {
			return errors.New("hf build: cannot combine GOFLAGS -toolexec with compile-time AOP")
		}
	}
	tmp, err := os.MkdirTemp("", "hf-help-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	t, err := template.New("app help").Parse(appHelpSource)
	if err != nil {
		return err
	}
	var src bytes.Buffer
	src.WriteString(appQuerySource)
	if err := t.Execute(&src, help); err != nil {
		return err
	}
	actual := filepath.Join(tmp, appHelpFile)
	if err := os.WriteFile(actual, src.Bytes(), 0600); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]map[string]string{"Replace": {virtual: actual}})
	if err != nil {
		return err
	}
	overlay := filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return err
	}
	buildArgs := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-overlay=" + overlay}
	if usesAOP {
		flag, err := aopToolexecFlag(root, "", "-mod=readonly")
		if err != nil {
			return err
		}
		buildArgs = append(buildArgs, flag)
	}
	buildArgs = append(buildArgs, "-o", output, ".")
	_, err = goOutput(root, buildArgs...)
	return err
}
