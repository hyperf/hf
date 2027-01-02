package aopcompiler

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// cmd/cover combines the target package with the //line basename.
// Use a unique basename per declaration so a copied closure cannot alias
// another copy or a real file in the target package.
func (d crossDecl) directiveName(i int) string {
	for n := range ast.Preorder(d.call) {
		if _, ok := n.(*ast.FuncLit); ok {
			return fmt.Sprintf("%s.%d.hf-aop", d.sourceName(), i)
		}
	}
	return d.sourceName()
}

type coverPoint struct{ line, col int }

func (p coverPoint) compare(q coverPoint) int {
	return cmp.Or(cmp.Compare(p.line, q.line), cmp.Compare(p.col, q.col))
}

type coverSite struct {
	original, copy string
	start, end     coverPoint
}

// Use a private profile so an invalid build or mapping cannot corrupt an
// existing file. Keep cmd/go's output directory and -C handling.
func (o *Overlay) CoverProfile(dir, name, outdir string) (string, func() error) {
	if name == "" {
		name = o.profile
	}
	if outdir == "" {
		outdir = o.outputDir
	}
	if name == "" || len(o.sites) == 0 {
		return "", nil
	}
	if !filepath.IsAbs(name) {
		if !filepath.IsAbs(outdir) {
			outdir = filepath.Join(dir, outdir)
		}
		name = filepath.Join(outdir, name)
	}
	tmp := filepath.Join(o.tmp, "cover.out")
	return tmp, func() error {
		raw, err := os.ReadFile(tmp)
		if os.IsNotExist(err) {
			return nil // go test -c
		}
		if err != nil {
			return err
		}
		data, err := o.projectCoverage(raw)
		if err != nil {
			return err
		}
		return os.WriteFile(name, data, 0666)
	}
}

type coverBlock struct {
	start, end coverPoint
	statements int
	count      uint64
	row        int
}

func (p *coverBlock) compare(q *coverBlock) int {
	return cmp.Or(p.start.compare(q.start), p.end.compare(q.end))
}

func (o *Overlay) projectCoverage(raw []byte) ([]byte, error) {
	rows := bytes.SplitAfter(raw, []byte("\n"))
	mode := string(bytes.TrimSpace(rows[0]))
	if mode != "mode: set" && mode != "mode: count" && mode != "mode: atomic" {
		return nil, fmt.Errorf("unexpected Go coverage mode %q", mode)
	}
	// Keep the declaring copy's exact source ranges, including the original
	// indentation and identifier widths. Only the target copy executes.
	files := map[string]map[string]*coverBlock{}
	for _, s := range o.sites {
		files[s.original] = map[string]*coverBlock{}
		files[s.copy] = map[string]*coverBlock{}
	}
	for i, line := range rows {
		colon := bytes.LastIndexByte(line, ':')
		if colon < 0 {
			continue
		}
		blocks := files[string(line[:colon])]
		if blocks == nil {
			continue
		}
		var b coverBlock
		b.row = i
		if _, err := fmt.Sscanf(string(line[colon+1:]), "%d.%d,%d.%d %d %d", &b.start.line, &b.start.col, &b.end.line, &b.end.col, &b.statements, &b.count); err != nil {
			return nil, fmt.Errorf("invalid Go coverage block %q: %w", line, err)
		}
		key := string(line[:bytes.LastIndexByte(line, ' ')])
		if prev := blocks[key]; prev != nil {
			if mode == "mode: set" {
				prev.count |= b.count
			} else {
				prev.count += b.count
			}
			rows[i] = nil
		} else {
			blocks[key] = &b
		}
	}
	for _, s := range o.sites {
		var src, dst []*coverBlock
		for _, b := range files[s.original] {
			if b.start.compare(s.start) >= 0 && b.end.compare(s.end) <= 0 {
				src = append(src, b)
			}
		}
		for _, b := range files[s.copy] {
			rows[b.row] = nil
			dst = append(dst, b)
		}
		// Either package may be outside -coverpkg. Never publish synthetic files.
		if len(src) == 0 || len(dst) == 0 {
			continue
		}
		if len(src) != len(dst) {
			return nil, fmt.Errorf("aop: unmatched coverage blocks in %s:%d", s.original, s.start.line)
		}
		slices.SortFunc(src, (*coverBlock).compare)
		slices.SortFunc(dst, (*coverBlock).compare)
		for i, b := range src {
			if b.statements != dst[i].statements {
				return nil, fmt.Errorf("aop: changed coverage block in %s:%d", s.original, b.start.line)
			}
			b.count = dst[i].count
		}
	}
	for _, blocks := range files {
		for _, b := range blocks {
			line := rows[b.row]
			if line == nil {
				continue
			}
			end := bytes.LastIndexByte(line, ' ') + 1
			line = strconv.AppendUint(line[:end:end], b.count, 10)
			rows[b.row] = append(line, '\n')
		}
	}
	return bytes.Join(rows, nil), nil
}
