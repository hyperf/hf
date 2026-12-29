package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
	"github.com/hyperf/hf/src/internal/compiler"
)

func TestDescribeArguments(t *testing.T) {
	for _, args := range [][]string{
		nil, {"unknown"}, {"routes", ""}, {"routes", "a", "b"}, {"routes", "dir", "--json"},
		{"listeners", "--method", "GET"}, {"aspects", "--path", "/"},
		{"routes", "--method"}, {"routes", "--method", "--json"}, {"routes", "--method", "get post"},
		{"routes", "--path", "users"}, {"routes", "--path", "/bad\x1b[0m"},
		{"routes", "--method", "GET", "--method", "POST"}, {"routes", "--json", "--json"},
		{"routes", "--path", "/a", "--path", "/b"}, {"routes", "--unknown"},
	} {
		if _, err := parseDescribe(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, input := range []string{"\x1b[1m", "/a\u202eb", "GET\r", "x\ty", "name\u200d"} {
		if hfPrintable(input) {
			t.Fatalf("accepted unsafe display value %q", input)
		}
	}
}

func TestDescribeAssembly(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("HF_HTTP_ADDR", "invalid")
	root := filepath.Join(t.TempDir(), "orders app")
	if err := bundle.Create(root, "example.org/shop"); err != nil {
		t.Fatal(err)
	}
	const extra = `package orders

import (
	"context"
	"net/http"
	"github.com/hyperf/hf/src/aspect"
	"github.com/hyperf/hf/src/web"
)

func init() { panic("describe must not run user code") }

//hyperf:route GET /orders-extra
func Extra(*http.Request) (web.Response, error) { return web.Response{}, nil }

//hyperf:event
type Shipment struct{}
func (*Shipment) Audit(string) {}

//hyperf:listen
func Second(context.Context, *Shipment) error { return nil }

//hyperf:listen
func First(context.Context, *Shipment) error { return nil }

type Inspector struct{}
type advice = aspect.Method[string, string]

//hyperf:weave rule 10 Read*
func (*Inspector) guard(_ string, next advice) advice { return next }

//hyperf:weave Read rules
func (*Inspector) read(_ context.Context, key string) (string, error) { return key, nil }
`
	if err := os.WriteFile(filepath.Join(root, "modules/orders/extra.go"), []byte(extra), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := compiler.Generate(root, false)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := writeDescription(&out, []string{"routes", "--method", "get", "--path", "/orders", "--json", root}); err != nil {
		t.Fatal(err)
	}
	var routes []routeDescription
	if err := json.Unmarshal(out.Bytes(), &routes); err != nil || len(routes) != 2 ||
		routes[0].Path != "/orders/{id}" || routes[1].Path != "/orders/{id}/receipt" ||
		routes[0].Method != "GET" || routes[0].Symbol != "example.org/shop/modules/transport.Get" ||
		!strings.HasPrefix(routes[0].Source, "modules/transport/entry.go:") {
		t.Fatalf("unexpected filtered routes %s (%v)", out.String(), err)
	}

	render := func(args ...string) string {
		t.Helper()
		options, err := parseDescribe(args)
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := options.report(&out, plan); err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{root, "inputs", "construction", "must not run user code"} {
			if strings.Contains(out.String(), private) {
				t.Fatalf("exposed %q in %s", private, out.String())
			}
		}
		return out.String()
	}
	if got := render("routes", "--path", "/absent", "--json"); got != "[]\n" {
		t.Fatalf("expected empty array, got %q", got)
	}
	listeners := render("listeners", "--json")
	var matches []listenerDescription
	if err := json.Unmarshal([]byte(listeners), &matches); err != nil || len(matches) != 6 {
		t.Fatalf("unexpected listeners %s (%v)", listeners, err)
	}
	const pkg = "example.org/shop/modules/orders."
	for i, want := range []struct {
		event, listener string
		priority        int
	}{
		{"OrderPaid", "Log", 30}, {"OrderPaid", "Apply", 20}, {"OrderPaid", "Send", 10},
		{"Shipment", "Log", 30}, {"Shipment", "Second", 0}, {"Shipment", "First", 0},
	} {
		m := matches[i]
		if m.Event != pkg+want.event || m.Symbol != pkg+want.listener || m.Priority != want.priority || m.Source == "" {
			t.Fatalf("listener %d = %#v", i, m)
		}
	}
	aspects := render("aspects", "--json")
	var declarations []aspectDescription
	if err := json.Unmarshal([]byte(aspects), &declarations); err != nil || len(declarations) != 3 ||
		declarations[0].Declaration != "rule 10 Read*" || declarations[1].Declaration != "Read rules" ||
		declarations[2].Declaration != "Pay logCall:10 policy:100" {
		t.Fatalf("unexpected weave declarations %s (%v)", aspects, err)
	}
	for subject, part := range map[string]string{
		"routes": "/orders-extra", "listeners": pkg + "Shipment", "aspects": "rule 10 Read*",
	} {
		got := render(subject)
		if !strings.Contains(got, "SOURCE") || !strings.Contains(got, part) || got != render(subject) {
			t.Fatalf("%s text = %q", subject, got)
		}
	}
	for _, entry := range plan.Entries {
		if entry.Kind == "route" {
			entry.Arguments[1] = "/unsafe\x1b[2J"
			if _, err := declaredRoutes(plan); err == nil {
				t.Fatal("accepted terminal control character in declared route")
			}
			break
		}
	}
	manifest := filepath.Join(root, "wired", "manifest.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"describe", "routes", root}); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale assembly error, got %v", err)
	}
	if after, err := os.ReadFile(manifest); err != nil || !bytes.Equal(raw, after) {
		t.Fatal("describe rewrote stale assembly")
	}
}
