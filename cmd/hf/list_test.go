package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestListToolCommands(t *testing.T) {
	var text, data bytes.Buffer
	if err := listTools(&text, nil); err != nil {
		t.Fatal(err)
	}
	if err := listTools(&data, []string{"--json"}); err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Commands []toolCommand `json:"commands"`
	}
	if err := json.Unmarshal(data.Bytes(), &inventory); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, c := range inventory.Commands {
		if c.Name == "" || !strings.HasPrefix(c.Usage, "hf "+c.Name) || !strings.Contains(text.String(), c.Usage+"\n") || !strings.Contains(usage, c.Usage) || slices.Contains(names, c.Name) {
			t.Fatalf("invalid listing: %+v", c)
		}
		if strings.HasPrefix(c.Name, "make ") {
			module := c.Name != "make migration" && c.Name != "make model"
			if strings.Contains(c.Usage, "[--pkg PACKAGE] NAME [DIR]") != module {
				t.Fatalf("wrong package option: %+v", c)
			}
		}
		names = append(names, c.Name)
	}
	if !slices.IsSorted(names) {
		t.Fatal(names)
	}
	for _, n := range []string{"build", "component check", "describe routes", "describe listeners", "describe aspects", "help", "list", "make request", "make middleware", "make listener", "make aspect", "update", "version"} {
		if !slices.Contains(names, n) {
			t.Errorf("missing %q", n)
		}
	}
	for _, args := range [][]string{{"--invalid"}, {"--json", "--json"}, {"app"}} {
		var w bytes.Buffer
		if err := listTools(&w, args); err == nil || w.Len() != 0 {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestAspectHelp(t *testing.T) {
	for _, name := range []string{"make aspect", "aop gen"} {
		var text bytes.Buffer
		if err := writeHelp(&text, strings.Fields(name)); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"hf make aspect", "//hyperf:weave", "hf aop gen", "compile-time advice"} {
			if !strings.Contains(text.String(), want) {
				t.Fatalf("%s: missing %q in %s", name, want, text.String())
			}
		}
	}
}
