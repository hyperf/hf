package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hyperf/hf/internal/aopcompiler"
	"github.com/hyperf/hf/internal/compiler"
	"github.com/hyperf/hf/weaving"
)

// Keep the two execution models distinct. A checked wrapper is on disk, but
// a compile binding is only a plan until an HF build actually weaves it.
type aopCheckReport struct {
	OK             bool            `json:"ok"`
	Strict         bool            `json:"strict"`
	Pattern        string          `json:"pattern"`
	Packages       int             `json:"packages"`
	Weave          []aopWrapper    `json:"weave"`
	CompileChecked bool            `json:"compile_checked"`
	Compile        []aopAdvice     `json:"compile"`
	Diagnostics    []aopDiagnostic `json:"diagnostics"`
}

type aopWrapper struct {
	Package  string        `json:"package"`
	File     string        `json:"file"`
	State    string        `json:"state"`
	Bindings []aopLocation `json:"bindings"`
}

type aopLocation struct {
	Target   string `json:"target"`
	Advice   string `json:"advice"`
	Priority int64  `json:"priority"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

type aopAdvice struct {
	Package string `json:"package"`
	aopLocation
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Required bool   `json:"required"`
}

type aopDiagnostic struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func runAOPCheck(w io.Writer, args []string) error {
	r := aopCheckReport{OK: true, Weave: []aopWrapper{}, Compile: []aopAdvice{}, Diagnostics: []aopDiagnostic{}}
	asJSON := false
	for _, arg := range args {
		switch {
		case arg == "--strict" && !r.Strict && r.Pattern == "":
			r.Strict = true
		case arg == "--json" && !asJSON && r.Pattern == "":
			asJSON = true
		case r.Pattern == "" && strings.TrimSpace(arg) != "" && !strings.HasPrefix(arg, "-") && !aopcompiler.IsGoFile(".", arg):
			r.Pattern = arg
		default:
			return errors.New("usage: " + aopCheckUsage)
		}
	}
	if r.Pattern == "" {
		r.Pattern = "./..."
	}
	// Discovery stays in module mode to avoid writing go.work.sum. Still
	// diagnose legacy bindings in an explicitly selected workspace.
	work := applicationWork()
	err := withOfflineQueryGo(".", func() error {
		if filepath.IsAbs(work) {
			if err := aopcompiler.CheckLegacyBindings(filepath.Dir(work)); err != nil {
				return err
			}
		}
		return r.inspect()
	})
	if err != nil {
		r.problem("analysis", err.Error())
	}
	if asJSON {
		err = json.NewEncoder(w).Encode(r)
	} else {
		_, err = io.WriteString(w, r.text())
	}
	if err != nil {
		return err
	}
	if !r.OK {
		return applicationExit(1)
	}
	return nil
}

func (r *aopCheckReport) problem(code, message string) {
	r.OK = false
	r.Diagnostics = append(r.Diagnostics, aopDiagnostic{"error", code, message})
}

func (r *aopCheckReport) inspect() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	// Do not request export data until the wrappers are checked. Missing or
	// obsolete methods can prevent compilation of the entire application.
	out, err := goOutput(".", "list", "-e", "-deps", "-json=Dir,Name,ImportPath,Module,GoFiles,CgoFiles,DepOnly,Error", "--", r.Pattern)
	if err != nil {
		return err
	}
	var units []compiler.SourcePackage
	var entry string
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var pkg struct {
			compiler.SourcePackage
			DepOnly bool
			Error   *struct{ Pos, Err string }
		}
		if err := dec.Decode(&pkg); err != nil {
			return err
		}
		units = append(units, pkg.SourcePackage)
		if pkg.DepOnly {
			continue
		}
		local := pkg.Dir != "" && pkg.InModule(cwd)
		if pkg.Error != nil {
			// A renamed package or damaged generated header can itself cause
			// a go list error. Still inspect the available local sources.
			where := pkg.Error.Pos
			if where == "" {
				where = pkg.ImportPath
			}
			r.problem("analysis", where+": "+pkg.Error.Err)
			if !local {
				continue
			}
		}
		if !local {
			return fmt.Errorf("expected packages in the main module, got %q", pkg.ImportPath)
		}
		r.Packages++
		if pkg.Name == "main" {
			entry = r.Pattern
		}
		dir, err := filepath.Rel(cwd, pkg.Dir)
		if err != nil {
			return err
		}
		// Include cgo input when looking for unsupported weave declarations.
		info, err := weaving.Inspect(pkg.Dir, pkg.Files())
		if err != nil {
			r.problem("weave_error", fmt.Sprintf("%s: %v", pkg.ImportPath, err))
			continue
		}
		if info.State == "none" {
			continue
		}
		if len(pkg.CgoFiles) > 0 && len(info.Bindings) > 0 {
			r.problem("weave_error", pkg.ImportPath+": weaving does not support cgo targets")
			continue
		}
		wrapper := aopWrapper{Package: pkg.ImportPath, File: filepath.ToSlash(filepath.Join(dir, "zz_hyperf_weave.gen.go")), State: info.State, Bindings: []aopLocation{}}
		for _, b := range info.Bindings {
			wrapper.Bindings = append(wrapper.Bindings, aopLocation{b.Target, b.Advice, b.Priority, filepath.ToSlash(filepath.Join(dir, b.File)), b.Line})
		}
		r.Weave = append(r.Weave, wrapper)
		switch info.State {
		case "missing", "stale":
			r.problem("wrapper_"+info.State, fmt.Sprintf("%s is %s. Run hf generate . from the application root or hf weave %q for this package.", wrapper.File, info.State, filepath.ToSlash(dir)))
		case "orphan":
			r.problem("wrapper_orphan", wrapper.File+" has no active //hyperf:weave targets. Check build tags and file ownership. Restore the declarations or move the obsolete generated file aside, then regenerate and recheck.")
		}
	}
	if r.Packages == 0 && r.OK {
		return fmt.Errorf("no packages matched %q in the main module", r.Pattern)
	}
	if !r.OK {
		return nil
	}
	unwoven, err := compiler.ComponentBindings(cwd, units)
	if err != nil {
		return err
	}
	for _, b := range unwoven {
		if b.Required || r.Strict {
			r.problem("dependency_binding", b.Message)
		} else {
			r.Diagnostics = append(r.Diagnostics, aopDiagnostic{"warning", "dependency_binding", b.Message})
		}
	}
	// A single executable must see the same rules as its actual build.
	// Library queries and module-wide checks also find callers' bindings.
	if r.Packages != 1 || r.Pattern == "./..." {
		entry = ""
	}
	hooks, err := aopcompiler.BindingsFrom(cwd, nil, entry, r.Pattern)
	if err != nil {
		return err
	}
	optional := 0
	for _, h := range hooks {
		file, err := filepath.Rel(cwd, h.File)
		if err != nil {
			return err
		}
		r.Compile = append(r.Compile, aopAdvice{
			Package: h.Package, Kind: h.Kind, Source: h.Source, Required: h.Required,
			aopLocation: aopLocation{h.Target, h.Advice, int64(h.Priority), filepath.ToSlash(file), h.Line},
		})
		if !h.Required {
			optional++
		}
	}
	r.CompileChecked = true
	if optional > 0 {
		msg := fmt.Sprintf("Optional bindings without aop.Require = %d. Plain Go skips compile-time advice. Use hf test and hf build. For mandatory advice, wrap Weave in aop.Require.", optional)
		if r.Strict {
			r.problem("optional_binding", msg)
		} else {
			r.Diagnostics = append(r.Diagnostics, aopDiagnostic{"warning", "optional_binding", msg})
		}
	}
	return nil
}

func (r *aopCheckReport) text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "AOP source check %s (packages=%d)\n", r.Pattern, r.Packages)
	for _, wrapper := range r.Weave {
		fmt.Fprintf(&out, "weave %s %s %s\n", wrapper.Package, wrapper.State, wrapper.File)
		for _, b := range wrapper.Bindings {
			fmt.Fprintf(&out, "  %s %d %s %s:%d\n", b.Target, b.Priority, b.Advice, b.File, b.Line)
		}
	}
	if !r.CompileChecked {
		fmt.Fprintln(&out, "Compile-time analysis incomplete. Resolve the errors and rerun hf aop check.")
	} else if len(r.Compile) == 0 && len(r.Weave) == 0 && len(r.Diagnostics) == 0 {
		fmt.Fprintln(&out, "No AOP bindings in the selected source files.")
	}
	for _, b := range r.Compile {
		protection := "optional"
		if b.Required {
			protection = "required"
		}
		fmt.Fprintf(&out, "compile %s %s %d %s %s %s %s %s:%d\n", b.Package, b.Target, b.Priority, b.Kind, b.Advice, b.Source, protection, b.File, b.Line)
	}
	if len(r.Compile) > 0 {
		fmt.Fprintln(&out, "Compile bindings require hf go or hf build. Unwoven required bindings fail at package initialization.")
	}
	for _, d := range r.Diagnostics {
		fmt.Fprintf(&out, "%s [%s] %s\n", d.Level, d.Code, d.Message)
	}
	return out.String()
}
