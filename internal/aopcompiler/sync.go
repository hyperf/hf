package aopcompiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hyperf/hf/internal/aopcomments"
)

// Sync puts one comment block at the end of each active target file.
// A separate group leaves doc comments, source lines and directives in place.
func Sync(dir, pattern, mode string, flags []string) error {
	o, err := diagnosticOverlay(dir, flags, "", []string{pattern})
	if err != nil {
		return err
	}
	defer o.Close()
	flags, err = o.Flags(flags)
	if err != nil {
		return err
	}
	pkgs, err := o.packages(dir, flags, []string{pattern})
	if err != nil {
		return err
	}
	generated := map[string]*bytes.Buffer{}
	if mode != "clean" {
		plans, err := plansFor(dir, flags, pkgs)
		if err != nil {
			return err
		}
		for _, p := range plans {
			if !p.deps.listed[p.pkg.Path()].local {
				continue
			}
			if err = p.snapshots(generated); err != nil {
				return err
			}
		}
	}
	type change struct {
		path      string
		old, next []byte
		perm      os.FileMode
	}
	var changes []change
	for _, pkg := range pkgs {
		if pkg.DepOnly || !pkg.local {
			continue
		}
		// A local package may also have external rules. Skip only the
		// overlay files so its real sources reflect the full advice chain.
		for _, name := range slices.Concat(pkg.GoFiles, pkg.CgoFiles) {
			path := filepath.Join(pkg.Dir, name)
			if pkg.overlay[path] != "" {
				continue
			}
			old, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b := generated[path]
			if b == nil && !bytes.Contains(old, []byte(aopcomments.Begin)) {
				continue
			}
			base, err := stripSnapshots(path, old)
			if err != nil {
				return err
			}
			next := bytes.Clone(base)
			if b != nil {
				eol := "\n"
				if bytes.Contains(base, []byte("\r\n")) || !bytes.Contains(base, []byte("\n")) && bytes.Contains(old, []byte("\r\n")) {
					eol = "\r\n"
				}
				noLF := !bytes.HasSuffix(base, []byte("\n"))
				if noLF {
					next = append(next, eol...)
				}
				var block bytes.Buffer
				block.WriteString("\n" + aopcomments.Begin + "\n")
				if noLF {
					block.WriteString("// Original has no final newline\n")
				}
				block.Write(b.Bytes())
				block.WriteString(aopcomments.End + "\n")
				if eol == "\r\n" {
					next = append(next, bytes.ReplaceAll(block.Bytes(), []byte("\n"), []byte("\r\n"))...)
				} else {
					next = append(next, block.Bytes()...)
				}
			}
			if bytes.Equal(old, next) {
				continue
			}
			if mode == "check" {
				return fmt.Errorf("stale AOP snapshot: %s", path)
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Mode().Perm()&0222 == 0 {
				return fmt.Errorf("cannot rewrite %s", path)
			}
			changes = append(changes, change{path, old, next, info.Mode().Perm()})
		}
	}
	for _, c := range changes {
		f, err := os.CreateTemp(filepath.Dir(c.path), ".hf-aop-*")
		if err != nil {
			return err
		}
		tmp := f.Name()
		if err = f.Chmod(c.perm); err == nil {
			_, err = f.Write(c.next)
		}
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil {
			if now, e := os.ReadFile(c.path); e != nil || !bytes.Equal(now, c.old) {
				err = fmt.Errorf("source changed during sync: %s", c.path)
			} else {
				err = os.Rename(tmp, c.path)
			}
		}
		if err != nil {
			os.Remove(tmp)
			return err
		}
	}
	return nil
}

func stripSnapshots(path string, data []byte) ([]byte, error) {
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	ignored, err := aopcomments.Filter(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, g := range file.Comments {
		if !ignored[g.List[0]] {
			continue
		}
		start := fs.PositionFor(g.Pos(), false).Offset
		end := fs.PositionFor(g.End(), false).Offset
		prev1, ok1 := trimLineBreak(data[:start])
		prev2, ok2 := trimLineBreak(prev1)
		if !ok1 || !ok2 || len(bytes.TrimSpace(data[end:])) > 0 {
			return nil, fmt.Errorf("unexpected AOP snapshot location in %s", path)
		}
		if len(g.List) > 2 && g.List[1].Text == "// Original has no final newline" {
			return prev2, nil
		}
		return prev1, nil
	}
	return data, nil
}

func trimLineBreak(b []byte) ([]byte, bool) {
	if bytes.HasSuffix(b, []byte("\r\n")) {
		return b[:len(b)-2], true
	}
	if bytes.HasSuffix(b, []byte("\n")) {
		return b[:len(b)-1], true
	}
	return nil, false
}

func (p plan) snapshots(out map[string]*bytes.Buffer) error {
	targets := wovenTargets(p.targets)
	if len(targets) == 0 {
		return nil
	}
	data, _, err := p.entries(targets)
	if err != nil {
		return err
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "entries.go", data, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	i := 0
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if i == len(targets) { // listener bridges follow the target wrappers
			break
		}
		t := targets[i]
		i++
		// go list -compiled may identify cgo inputs by a cache hash. Map
		// the package clause back to an active source, ignoring any //line
		// directives at the target itself. Never write to the cache.
		pos, err := p.bindingPosition(t.file.syntax.Package)
		if err != nil {
			return fmt.Errorf("cannot sync %s: %w", p.targetName(&t), err)
		}
		path := pos.Filename
		if out[path] == nil {
			out[path] = new(bytes.Buffer)
		}
		b := out[path]
		for _, v := range t.variants() {
			if len(v.hooks) == 0 {
				continue
			}
			var names []string
			for _, h := range v.hooks {
				names = append(names, fmt.Sprintf("%s (priority=%d)", h.name, h.priority))
			}
			fmt.Fprintf(b, "// Target: %s\n// Woven order: %s\n", p.targetName(v), strings.Join(names, " -> "))
		}
		var code bytes.Buffer
		if err := writeMetadata(&code, fs, f, fn); err != nil {
			return err
		}
		if err := format.Node(&code, fs, fn); err != nil {
			return err
		}
		for line := range strings.SplitSeq(code.String(), "\n") {
			if line == "" {
				b.WriteString("//\n")
			} else {
				fmt.Fprintf(b, "// %s\n", line)
			}
		}
	}
	return nil
}
