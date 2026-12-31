// Package blade converts a small, explicit subset of trusted Blade templates.
// It never executes PHP. Unsupported expressions must be migrated by hand.
package blade

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hyperf/hf/view"
)

var (
	action    = regexp.MustCompile(`\{\{|\{!!|<\?|(?i:</?x[-:])|@[a-zA-Z_]|@@|@\{`)
	echo      = regexp.MustCompile(`^\{\{\s*\$([a-zA-Z_][a-zA-Z0-9_]*)\s*\}\}`)
	branch    = regexp.MustCompile(`^@if\s*\(\s*\$([a-zA-Z_][a-zA-Z0-9_]*)\s*\)`)
	include   = regexp.MustCompile(`^@include\s*\(\s*'([a-zA-Z0-9_./-]+)'\s*\)`)
	otherwise = regexp.MustCompile(`^@else\b`)
	end       = regexp.MustCompile(`^@endif\b`)
)

// New accepts simple variable echos, boolean conditions and named includes.
// Use maps to preserve lower-case variable names. Templates are trusted application code.
func New(files map[string]string) (*view.Renderer, error) {
	converted := make(map[string]string, len(files))
	for name, source := range files {
		text, err := convert(source)
		if err != nil {
			return nil, fmt.Errorf("blade %q: %w", name, err)
		}
		converted[name] = text
	}
	return view.New(converted)
}

func convert(source string) (string, error) {
	var out strings.Builder
	for rest := source; ; {
		pos := action.FindStringIndex(rest)
		if pos == nil {
			out.WriteString(rest)
			return out.String(), nil
		}
		out.WriteString(rest[:pos[0]])
		rest = rest[pos[0]:]
		if m := echo.FindStringSubmatch(rest); m != nil {
			out.WriteString("{{." + m[1] + "}}")
			rest = rest[len(m[0]):]
		} else if m := branch.FindStringSubmatch(rest); m != nil {
			out.WriteString("{{if ." + m[1] + "}}")
			rest = rest[len(m[0]):]
		} else if m := include.FindStringSubmatch(rest); m != nil {
			fmt.Fprintf(&out, "{{template %q .}}", m[1])
			rest = rest[len(m[0]):]
		} else if otherwise.MatchString(rest) {
			out.WriteString("{{else}}")
			rest = rest[len("@else"):]
		} else if end.MatchString(rest) {
			out.WriteString("{{end}}")
			rest = rest[len("@endif"):]
		} else {
			return "", fmt.Errorf("unsupported syntax at byte %d", len(source)-len(rest))
		}
	}
}
