package hf

import (
	"encoding/json"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func TestRuntimePackageLayout(t *testing.T) {
	for _, opts := range []ProjectOptions{
		{Preset: "minimal"}, {Preset: "orders"}, {Preset: "service"},
		{Preset: "minimal", Version: "v0.1.0"},
	} {
		version := opts.Version
		root := filepath.Join(t.TempDir(), "demo")
		if err := CreateProject(root, "example.org/demo", opts); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, "framework", "src")); !os.IsNotExist(err) {
			t.Fatalf("unexpected nested runtime for %q: %v", version, err)
		}
		if _, err := os.Stat(filepath.Join(root, "framework", "kernel", "app.go")); (version == "" && err != nil) || (version != "" && !os.IsNotExist(err)) {
			t.Fatalf("unexpected runtime layout for %q: %v", version, err)
		}
		if version == "" {
			for _, excluded := range []string{"interop", "async", "data", "modelcache", "orm/modelcache", "aop/testdata", "web/session", "provider"} {
				if _, err := os.Stat(filepath.Join(root, "framework", excluded)); !os.IsNotExist(err) {
					t.Errorf("%s: unexpected package %s: %v", opts.Preset, excluded, err)
				}
			}
			_, cacheErr := os.Stat(filepath.Join(root, "framework", "cache", "cache.go"))
			if opts.Preset == "service" {
				if cacheErr != nil {
					t.Errorf("service: missing cache package: %v", cacheErr)
				}
			} else if !os.IsNotExist(cacheErr) {
				t.Errorf("%s: unexpected cache package: %v", opts.Preset, cacheErr)
			}
			for _, pkg := range []string{"hftest", "hftest/factory", "hftest/fake", "database/transaction", "cache/lru", "internal/configpath", "config/provider", "aop", "aop/internal/runtime", "aop/aoptest"} {
				files, err := filepath.Glob(filepath.Join(root, "framework", pkg, "*.go"))
				if err != nil {
					t.Fatal(err)
				}
				if len(files) == 0 {
					t.Errorf("%s: missing offline %s package", opts.Preset, pkg)
				}
				for _, file := range files {
					if strings.HasSuffix(file, "_test.go") {
						t.Errorf("framework test copied into consumer: %s", file)
					}
				}
			}
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			data, err := os.ReadFile(path)
			if strings.Contains(string(data), Framework+"/src/") {
				t.Errorf("stale HF import in %s", path)
			}
			if version != "" && strings.Contains(string(data), Framework+"/hftest") {
				t.Errorf("pinned template requires hftest in %s", path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStarterJobImports(t *testing.T) {
	for _, version := range []string{"", "v0.1.0"} {
		root := filepath.Join(t.TempDir(), "demo")
		opts := ProjectOptions{Preset: "minimal", With: []string{"queue"}, Version: version}
		if err := CreateProject(root, "example.org/demo", opts); err != nil {
			t.Fatal(err)
		}
		source, err := os.ReadFile(filepath.Join(root, "modules", "app", "queue.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), Framework+"/queue/redisjob") {
			t.Errorf("version %q: missing redisjob import", version)
		}
	}
}

func TestOutboxBundle(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts ProjectOptions
		want bool
	}{
		{"orders", ProjectOptions{}, false},
		{"minimal", ProjectOptions{Preset: "minimal"}, false},
		{"queue", ProjectOptions{With: []string{"queue"}}, false},
		{"database", ProjectOptions{With: []string{"database"}}, true},
		{"orm", ProjectOptions{With: []string{"orm"}}, true},
		{"cache", ProjectOptions{With: []string{"cache"}}, true},
		{"database-queue", ProjectOptions{With: []string{"database", "queue"}}, true},
		{"service", ProjectOptions{Preset: "service"}, true},
		{"pinned", ProjectOptions{Preset: "service", Version: "v1.2.3"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "app")
			if err := CreateProject(root, "example.org/app", tc.opts); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "framework", "queue", "outbox")
			files, err := os.ReadDir(dir)
			if !tc.want {
				if !os.IsNotExist(err) {
					t.Fatalf("unexpected outbox bundle: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if strings.HasSuffix(f.Name(), "_test.go") {
					t.Errorf("copied test file %s", f.Name())
				}
			}
			for _, name := range []string{"outbox.go", "schema.sql", "inbox.go", "inbox.sql"} {
				want, err := os.ReadFile(filepath.Join("queue", "outbox", name))
				if err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != string(want) {
					t.Errorf("missing or changed %s: %v", name, err)
				}
			}
		})
	}
}

func TestM16StarterSelection(t *testing.T) {
	for _, opts := range []ProjectOptions{
		{Preset: "unknown"}, {Preset: "orders", With: []string{"rpc"}}, {Preset: "service", With: []string{"orm"}},
		{With: []string{"schedule-local", "schedule"}}, {With: []string{"schedule", "schedule-local"}},
		{With: []string{"queue-core", "queue-core"}}, {With: []string{"fake"}}, {With: []string{"rpc", "rpc"}}, {With: []string{""}},
	} {
		root := filepath.Join(t.TempDir(), "app")
		if err := CreateProject(root, "example.org/test", opts); err == nil {
			t.Fatal(opts)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatal("invalid project left files")
		}
	}
	for _, tc := range []struct {
		opts ProjectOptions
		want string
	}{
		{ProjectOptions{Preset: "minimal"}, "http"},
		{ProjectOptions{With: []string{"cache"}}, "http,orm,cache"},
		{ProjectOptions{With: []string{"cache-store"}}, "http,cache-store"},
		{ProjectOptions{With: []string{"cache-store", "orm"}}, "http,orm,cache"},
		{ProjectOptions{With: []string{"queue-core"}}, "http,queue-core"},
		{ProjectOptions{With: []string{"queue-redis"}}, "http,queue-redis"},
		{ProjectOptions{With: []string{"schedule-local"}}, "http,schedule-local"},
		{ProjectOptions{With: []string{"queue-core", "queue-redis", "cache-store", "schedule-local"}}, "http,cache-store,queue-redis,schedule-local"},
		{ProjectOptions{With: []string{"schedule-local", "queue"}}, "http,queue,schedule-local"},
		{ProjectOptions{With: []string{"schedule", "queue-redis", "queue-core"}}, "http,queue,schedule"},
		{ProjectOptions{With: []string{"redis"}}, "http,redis"},
		{ProjectOptions{With: []string{"database"}}, "http,database"},
		{ProjectOptions{With: []string{"schedule"}}, "http,queue,schedule"},
		{ProjectOptions{With: []string{"rabbit"}}, "http,rabbit"},
		{ProjectOptions{With: []string{"rabbit", "queue"}}, "http,queue,rabbit"},
		{ProjectOptions{Preset: "minimal", With: []string{"queue", "orm", "rpc"}}, "http,rpc,orm,queue"},
		{ProjectOptions{Preset: "service"}, "http,rpc,orm,cache,queue,schedule,metrics"},
	} {
		st, err := selectStarter("example.org/test", tc.opts)
		if err != nil || st.Features() != tc.want {
			t.Fatal(st, err)
		}
		root := filepath.Join(t.TempDir(), "app")
		if err = CreateProject(root, st.Module, tc.opts); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]bool{
			"framework/starter/catalog": st.ORM, "framework/queue/redisjob/transition.lua": st.Queue,
			"framework/queue/rabbit": st.Rabbit, "modules/app/rabbit.go": st.Rabbit,
			"framework/macro":                     true,
			"framework/queue/redisjob":            st.Queue,
			"framework/queue/redisstream":         st.Streams(),
			"framework/starter/tasks":             st.Queue,
			"framework/starter/tasks/schedule.go": st.Schedule,
			"framework/components/queue":          st.Streams(),
			"framework/components/redis":          st.Redis(),
			"modules/app/queue.go":                st.Streams(),
			"modules/app/schedule.go":             st.Scheduler(),
			"framework/codec/json":                true,
			"framework/view/blade":                true,
			"framework/rpc/wire":                  true,
			"framework/openapi":                   true, "framework/httpserver": true,
			"framework/counter":                st.Redis(),
			"framework/poolguard/mysqlsession": true,
			"framework/cache/lru/cache.go":     true,
			"framework/cache/cache.go":         st.Cache, "framework/schedule": st.Scheduler(),
			"modules/app/rpc.go": st.RPC, "modules/app/redis.go": st.Redis(), "modules/orders": false,
			"modules/app/metrics.go": st.Metrics, ".dockerignore": true,
		} {
			_, err := os.Stat(filepath.Join(root, path))
			if (err == nil) != want {
				t.Fatalf("%s %s: %v", tc.want, path, err)
			}
		}
	}
}

func TestM16StarterCombinations(t *testing.T) {
	names := []string{"rpc", "orm", "cache", "queue", "schedule", "metrics"}
	for mask := 0; mask < 1<<len(names); mask++ {
		opts := ProjectOptions{Preset: "minimal"}
		for i, name := range names {
			if mask&(1<<i) != 0 {
				opts.With = append(opts.With, name)
			}
		}
		st, err := selectStarter("example.org/app", opts)
		if err != nil {
			t.Fatal(err)
		}
		err = fs.WalkDir(sources, "scaffold", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !st.includes(path) {
				return err
			}
			raw, err := sources.ReadFile(path)
			if err != nil {
				return err
			}
			data, err := st.render(path, raw)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".json.tmpl") && !json.Valid(data) {
				t.Fatal(st.Features(), path)
			}
			if strings.HasSuffix(path, ".go.tmpl") {
				if _, err := format.Source(data); err != nil {
					t.Fatal(st.Features(), path, err)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Log("64 feature selections rendered, Go syntax and JSON profiles checked")
}

func TestM16StarterDependencies(t *testing.T) {
	read := func(path string, raw []byte) map[string]string {
		f, err := modfile.Parse(path, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, r := range f.Require {
			m[r.Mod.Path] = r.Mod.Version
		}
		return m
	}
	b, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	main := read("go.mod", b)
	full, _ := selectStarter("example.org/test", ProjectOptions{With: []string{"cache", "schedule", "rabbit"}})
	for name, v := range read("runtime.mod", []byte("module "+Framework+"\n"+full.requirements())) {
		if main[name] != v {
			t.Fatalf("embedded version drift for %s", name)
		}
	}
}

func TestStarterComponents(t *testing.T) {
	names := []string{"database", "redis", "queue", "sentry", "metrics", "rpc", "cache", "schedule", "orm", "rabbit"}
	for mask := 0; mask < 1<<len(names); mask++ {
		opts := ProjectOptions{Preset: "minimal"}
		for i, name := range names {
			if mask&(1<<i) != 0 {
				opts.With = append(opts.With, name)
			}
		}
		st, err := selectStarter("example.org/app", opts)
		if err != nil {
			t.Fatal(err)
		}
		if !st.includes("cache/lru/cache.go") || st.includes("cache/cache.go") != st.Cache ||
			st.includes("components/database/component.go") != st.DB() ||
			st.includes("components/redis/component.go") != st.Redis() ||
			st.includes("components/queue/component.go") != st.Queue ||
			st.includes("queue/outbox/schema.sql") != st.DB() ||
			st.includes("queue/rabbit/publisher.go") != st.Rabbit ||
			strings.Contains(st.requirements(), "github.com/rabbitmq/amqp091-go ") != st.Rabbit ||
			st.includes("components/sentry/component.go") != st.Sentry ||
			st.includes("sentry/client.go") != st.Sentry {
			t.Fatal("inconsistent bundle", st.Features())
		}
		err = fs.WalkDir(sources, "scaffold", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !st.includes(path) {
				return err
			}
			raw, err := sources.ReadFile(path)
			if err != nil {
				return err
			}
			data, err := st.render(path, raw)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".json.tmpl") && !json.Valid(data) {
				t.Fatal(st.Features(), path)
			}
			if strings.HasSuffix(path, ".go.tmpl") {
				_, err = format.Source(data)
			}
			return err
		})
		if err != nil {
			t.Fatal(st.Features(), err)
		}
	}
	t.Logf("%d starter selections rendered and checked for Go syntax and JSON validity", 1<<len(names))
}

func TestProjectAgentsGuide(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  ProjectOptions
		entry string
	}{
		{"default", ProjectOptions{}, "modules/transport/"},
		{"orders", ProjectOptions{Preset: "orders"}, "modules/transport/"},
		{"minimal", ProjectOptions{Preset: "minimal"}, "modules/app/"},
		{"service", ProjectOptions{Preset: "service"}, "modules/app/"},
		{"components", ProjectOptions{With: []string{"database", "queue"}}, "modules/app/"},
	} {
		for mode, version := range map[string]string{"bundled": "", "pinned": "v1.2.3"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				root := filepath.Join(t.TempDir(), "app")
				opts := tc.opts
				opts.Version = version
				const name = "example.org/demo"
				if err := CreateProject(root, name, opts); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
				if err != nil {
					t.Fatal(err)
				}
				guide := string(b)
				for _, required := range []string{
					name, tc.entry, "hf generate .", "hf check .", "go test",
					"hf skills", "hf-assistant/SKILL.md", "references/", "quick-start/skills.md",
				} {
					if !strings.Contains(guide, required) {
						t.Errorf("missing %q", required)
					}
				}
				if strings.Contains(guide, "[[") || strings.Contains(guide, "{{module}}") {
					t.Error("unexpanded guide template")
				}
				if strings.Contains(guide, "`framework/`") != (version == "") || version != "" && !strings.Contains(guide, version) {
					t.Error("guide does not match dependency mode")
				}
				for _, dir := range []string{"modules/transport/", "modules/app/", "config/"} {
					_, err := os.Stat(filepath.Join(root, dir))
					if strings.Contains(guide, dir) != (err == nil) {
						t.Errorf("guide disagrees with project tree for %s", dir)
					}
				}
			})
		}
	}
}
