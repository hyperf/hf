package compiler

import (
	"fmt"
	"go/ast"
	"slices"
	"strings"
	"unicode"
)

// CommandHelp describes a registered application command. Usage and Example
// start with the command name, leaving the executable name to the caller.
type CommandHelp struct {
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
	Usage   string `json:"usage"`
	Example string `json:"example,omitempty"`
}

// CommandHelp returns the active commands in name order without starting the app.
func (p *Plan) CommandHelp() []CommandHelp {
	commands := slices.Clone(p.commands)
	slices.SortFunc(commands, func(a, b CommandHelp) int {
		return strings.Compare(a.Name, b.Name)
	})
	return commands
}

// Reserve only the three help directives. Other comments, including ordinary
// Go documentation, must not be copied into the executable.
func commandHelpTag(text string) string {
	if !strings.HasPrefix(text, "//hf:") {
		return ""
	}
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		text = text[:i]
	}
	switch text {
	case "//hf:summary", "//hf:usage", "//hf:example":
		return text
	}
	return ""
}

func helpControl(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

func readCommandHelp(name string, doc *ast.CommentGroup, consumed map[*ast.Comment]bool) (CommandHelp, error) {
	h := CommandHelp{Name: name}
	if strings.ContainsFunc(name, helpControl) {
		return h, fmt.Errorf("command name contains a control character")
	}
	for _, c := range doc.List {
		tag := commandHelpTag(c.Text)
		var dst *string
		switch tag {
		case "//hf:summary":
			dst = &h.Summary
		case "//hf:usage":
			dst = &h.Usage
		case "//hf:example":
			dst = &h.Example
		default:
			continue
		}
		consumed[c] = true
		if *dst != "" {
			return h, fmt.Errorf("duplicate %s", tag)
		}
		if strings.ContainsFunc(c.Text, helpControl) {
			return h, fmt.Errorf("%s contains a control character", tag)
		}
		value := strings.TrimSpace(c.Text[len(tag):])
		if value == "" {
			return h, fmt.Errorf("empty %s", tag)
		}
		if tag != "//hf:summary" {
			words, prefix := strings.Fields(value), strings.Fields(name)
			if len(words) < len(prefix) || !slices.Equal(words[:len(prefix)], prefix) {
				return h, fmt.Errorf("%s must start with command name %q", tag, name)
			}
		}
		*dst = value
	}
	return h, nil
}
