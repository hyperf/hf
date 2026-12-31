package main

import (
	"strings"
	"testing"
)

func TestHistoricalPackageMoves(t *testing.T) {
	before := &surface{modulePath: module, lines: []string{"viewengine\tfunc Blade(s string) error", "memory\ttype Local struct"}, contracts: map[string]string{
		"viewengine\tpackage name": "viewengine", "memory\tpackage name": "memory", "memory\tcomparable Local": "yes",
	}}
	after := &surface{modulePath: module, lines: []string{"view/blade\tfunc New(s string) error", "counter\ttype Local struct"}, contracts: map[string]string{
		"view/blade\tpackage name": "blade", "counter\tpackage name": "counter", "counter\tcomparable Local": "yes",
	}}
	if err := compatible(before, after); err == nil {
		t.Fatal("strict comparison accepted a removed package")
	}
	if err := migrateBaseline(before); err != nil {
		t.Fatal(err)
	}
	if err := compatible(before, after); err != nil {
		t.Fatal(err)
	}
	after.lines[0] = "view/blade\tfunc New(s []byte) error"
	delete(after.contracts, "counter\tcomparable Local")
	if err := compatible(before, after); err == nil || !strings.Contains(err.Error(), "func New(s string)") || !strings.Contains(err.Error(), "comparable Local") {
		t.Fatalf("missed signature or type contract change: %v", err)
	}
	after.contracts["memory\tpackage name"] = "memory"
	if err := migrateBaseline(after); err == nil {
		t.Fatal("merged two different baseline packages")
	}
}
