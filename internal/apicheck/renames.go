package main

import (
	"fmt"
	"path"
	"strings"
)

// migrateBaseline is only for explicit comparisons with archived Go surfaces.
// Keep snapshots and ordinary -base-root comparisons literal. A match here
// does not mean that an application using the old imports will compile.
func migrateBaseline(base *surface) error {
	moves := map[string]string{
		"application":    "httpserver",
		"memory":         "counter",
		"swagger":        "openapi",
		"protocol":       "rpc/wire",
		"serializer":     "codec/json",
		"viewengine":     "view/blade",
		"queue/reliable": "queue/redisjob",
		"macroable":      "macro",
	}
	for old, target := range moves {
		name, exists := base.contracts[old+"\tpackage name"]
		if !exists {
			continue
		}
		if name != path.Base(old) || base.contracts[target+"\tpackage name"] != "" {
			return fmt.Errorf("ambiguous historical package move %s -> %s", old, target)
		}
	}
	for i, line := range base.lines {
		pkg, decl, _ := strings.Cut(line, "\t")
		if target, ok := moves[pkg]; ok {
			if pkg == "viewengine" && strings.HasPrefix(decl, "func Blade(") {
				decl = "func New(" + strings.TrimPrefix(decl, "func Blade(")
			}
			base.lines[i] = target + "\t" + decl
		}
	}
	contracts := make(map[string]string, len(base.contracts))
	for key, value := range base.contracts {
		pkg, kind, _ := strings.Cut(key, "\t")
		if target, ok := moves[pkg]; ok {
			key = target + "\t" + kind
			if kind == "package name" {
				value = path.Base(target)
			}
		}
		contracts[key] = value
	}
	base.contracts = contracts
	return nil
}
