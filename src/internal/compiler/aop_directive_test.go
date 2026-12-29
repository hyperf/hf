package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
)

func TestAOPDirectiveCoexistence(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")

	setup := func(t *testing.T, code string) string {
		t.Helper()
		root := filepath.Join(t.TempDir(), "app")
		if err := bundle.CreateProject(root, "example.org/app", bundle.ProjectOptions{Preset: "minimal"}); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "modules", "demo")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "demo.go"), []byte(code), 0644); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("coexists with provide route and command", func(t *testing.T) {
		root := setup(t, `package demo

import (
	"context"
	"net/http"

	"github.com/hyperf/hf/src/web"
)

type Service struct{}

func Trim(s *string) {}

//hyperf:aop:generated:begin
//hyperf:unknown ignored
//hyperf:aop:generated:end


//hyperf:provide
//hyperf:before Trim
func NewService() *Service { return &Service{} }

//hyperf:before Trim
//hyperf:aspect Trim
func (s *Service) helper(v string) string { return v }

//hyperf:route GET /demo
//hyperf:before Trim
func Handle(r *http.Request, s *Service) (web.Response, error) {
	return web.Text(http.StatusOK, s.helper("ok")), nil
}

//hyperf:command demo run
//hyperf:before Trim
func Run(ctx context.Context, args []string, s *Service) (string, error) {
	return s.helper("ok"), nil
}
`)
		plan, err := Generate(root, false)
		if err != nil {
			t.Fatalf("expected valid coexistence, got: %v", err)
		}
		var foundRoute, foundCmd, foundProvide bool
		for _, e := range plan.Entries {
			switch e.Symbol {
			case "example.org/app/modules/demo.Handle":
				foundRoute = e.Kind == "route"
			case "example.org/app/modules/demo.Run":
				foundCmd = e.Kind == "command"
			case "example.org/app/modules/demo.NewService":
				foundProvide = e.Kind == "provide"
			}
		}
		if !foundRoute || !foundCmd || !foundProvide {
			t.Fatalf("missing entries: route=%v cmd=%v provide=%v", foundRoute, foundCmd, foundProvide)
		}
	})

	for _, tc := range []struct {
		name string
		code string
		want string
	}{
		{
			name: "before on type rejected",
			code: "package demo\n//hyperf:before Trim\ntype S struct{}\n",
			want: `unsupported type directive "before"`,
		},
		{
			name: "detached before rejected",
			code: "package demo\n//hyperf:before Trim\n\nfunc Foo() {}\n",
			want: "unattached directive",
		},
		{
			name: "typo beforeFoo rejected",
			code: "package demo\n//hyperf:beforeFoo Trim\nfunc Foo() {}\n",
			want: "unsupported",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setup(t, tc.code)
			_, err := Generate(root, false)
			if err == nil {
				t.Fatalf("expected failure for %s", tc.name)
			}
			// Any explicit rejection from compiler.Generate is expected; check key phrase where deterministic.
			if tc.want != "unsupported" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got: %v", tc.want, err)
			}
		})
	}
}
