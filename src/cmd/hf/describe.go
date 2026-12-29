package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/hyperf/hf/src/internal/compiler"
)

type describeOptions struct {
	subject, dir string
	hfRouteFilter
}

func parseDescribe(args []string) (describeOptions, error) {
	var opts describeOptions
	if len(args) == 0 || !slices.Contains([]string{"routes", "listeners", "aspects"}, args[0]) {
		return opts, errors.New(usage)
	}
	opts.subject, opts.dir = args[0], "."
	if !opts.parse(args[1:], opts.subject == "routes", &opts.dir) {
		return opts, errors.New(usage)
	}
	return opts, nil
}

func describe(args []string) error {
	return writeDescription(os.Stdout, args)
}

func writeDescription(out io.Writer, args []string) error {
	opts, err := parseDescribe(args)
	if err != nil {
		return err
	}
	plan, err := compiler.Generate(appRoot(opts.dir), true)
	if err != nil {
		return err
	}
	return opts.report(out, plan)
}

type routeDescription struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Symbol string `json:"symbol"`
	Source string `json:"source"`
}

// Only routes from the checked assembly are known before application startup.
func declaredRoutes(p *compiler.Plan) ([]routeDescription, error) {
	rows := []routeDescription{}
	for _, a := range p.Entries {
		if a.Kind != "route" {
			continue
		}
		method, path := a.Arguments[0], a.Arguments[1]
		if !hfPrintable(method, path, a.Symbol, a.Source) {
			return nil, errors.New("hf: non-printable route declaration")
		}
		rows = append(rows, routeDescription{strings.ToUpper(method), path, a.Symbol, a.Source})
	}
	slices.SortFunc(rows, func(a, b routeDescription) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Method, b.Method))
	})
	return rows, nil
}

type listenerDescription struct {
	Event    string `json:"event"`
	Priority int    `json:"priority"`
	Symbol   string `json:"symbol"`
	Source   string `json:"source"`
}

type aspectDescription struct {
	Declaration string `json:"declaration"`
	Symbol      string `json:"symbol"`
	Source      string `json:"source"`
}

func (o describeOptions) report(out io.Writer, p *compiler.Plan) error {
	switch o.subject {
	case "routes":
		rows, err := declaredRoutes(p)
		if err != nil {
			return err
		}
		rows = slices.DeleteFunc(rows, func(r routeDescription) bool {
			return !o.matches(r.Method, r.Path)
		})
		return printDescriptions(out, o.json, rows, "METHOD\tPATH\tSYMBOL\tSOURCE", func(r routeDescription) string {
			return strings.Join([]string{r.Method, r.Path, r.Symbol, r.Source}, "\t")
		})
	case "listeners":
		rows := []listenerDescription{}
		for _, a := range p.Entries {
			if a.Kind != "listen" {
				continue
			}
			for _, event := range a.Matches {
				if !hfPrintable(event, a.Symbol, a.Source) {
					return errors.New("hf: non-printable listener declaration")
				}
				rows = append(rows, listenerDescription{event, a.Priority, a.Symbol, a.Source})
			}
		}
		// Preserve registration order within each equal-priority group.
		slices.SortStableFunc(rows, func(a, b listenerDescription) int {
			return cmp.Or(strings.Compare(a.Event, b.Event), cmp.Compare(b.Priority, a.Priority))
		})
		return printDescriptions(out, o.json, rows, "EVENT\tPRIORITY\tSYMBOL\tSOURCE", func(r listenerDescription) string {
			return strings.Join([]string{r.Event, strconv.Itoa(r.Priority), r.Symbol, r.Source}, "\t")
		})
	case "aspects":
		// Report rules and targets as declared. Only the weaver resolves
		// receiver-specific matches and the final execution order.
		rows := []aspectDescription{}
		for _, a := range p.Entries {
			if a.Kind == "weave" {
				declaration := strings.Join(a.Arguments, " ")
				if !hfPrintable(declaration, a.Symbol, a.Source) {
					return errors.New("hf: non-printable aspect declaration")
				}
				rows = append(rows, aspectDescription{declaration, a.Symbol, a.Source})
			}
		}
		return printDescriptions(out, o.json, rows, "DECLARATION\tSYMBOL\tSOURCE", func(r aspectDescription) string {
			return strings.Join([]string{r.Declaration, r.Symbol, r.Source}, "\t")
		})
	}
	return errors.New(usage)
}

func printDescriptions[T any](out io.Writer, asJSON bool, rows []T, header string, format func(T) string) error {
	if asJSON {
		return json.NewEncoder(out).Encode(rows)
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(table, header); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(table, format(row)); err != nil {
			return err
		}
	}
	return table.Flush()
}
