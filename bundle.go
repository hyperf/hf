// Package hf creates applications with a relocatable runtime or a pinned
// framework module. See [github.com/hyperf/hf/kernel] for application startup.
package hf

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

//go:embed runtime.mod LICENSE.hyperf aop/*.go aop/internal/runtime/*.go aop/aoptest/*.go aspect/*.go config/*.go internal/configpath/*.go contextx/*.go invocation/*.go di/*.go event/*.go kernel/*.go config/provider/*.go web/*.go pipeline/*.go all:templates
//go:embed governance/*.go telemetry/*.go rpc/*.go rpc/wire/*.go discovery/*.go configcenter/*.go httpclient/*.go
//go:embed internal/errutil/*.go internal/jobwire/*.go internal/sqlparam/*.go queue/*.go queue/rabbit/*.go dag/*.go task/*.go process/*.go
//go:embed queue/outbox/*.go queue/outbox/schema.sql queue/outbox/inbox.sql
//go:embed collection/*.go snowflake/*.go openapi/*.go httpserver/*.go poolguard/mysqlsession/*.go
//go:embed counter/*.go
//go:embed hftest/*.go hftest/factory/*.go hftest/fake/*.go
//go:embed watcher/*.go carbon/*.go carbon/carbonsql/*.go carbon/locale/*.go constants/*.go rpn/*.go translation/*.go view/*.go view/blade/*.go filesystem/*.go elasticsearch/*.go elasticsearch/projection/*.go database/transaction/*.go
//go:embed database/*.go orm/*.go logger/*.go macro/*.go codec/json/*.go stringable/*.go validation/*.go resource/*.go
//go:embed all:scaffold starter/catalog/*.go starter/tasks/*.go cache/*.go cache/lru/*.go queue/redisstream/*.go queue/redisjob/*.go queue/redisjob/transition.lua schedule/*.go
//go:embed components/*/*.go sentry/*.go
var sources embed.FS

const Framework = "github.com/hyperf/hf"

// Create initializes an offline project with a relocatable runtime.
func Create(root, module string) error {
	return CreateVersion(root, module, "")
}

// CreateVersion writes a module-backed project when version is a canonical
// version, or an offline project when it is empty. It never runs the Go tool.
func CreateVersion(root, name, version string) error {
	return CreateProject(root, name, ProjectOptions{Version: version})
}

// CreateProject writes a project without executing its code or fetching dependencies.
func CreateProject(root, name string, opts ProjectOptions) error {
	st, err := selectStarter(name, opts)
	if err != nil {
		return err
	}
	version := opts.Version
	if module.CheckImportPath(name) != nil || name == Framework || strings.HasPrefix(name, Framework+"/") {
		return fmt.Errorf("invalid or reserved module path %q", name)
	}
	if version != "" && (!semver.IsValid(version) || module.CanonicalVersion(version) != version || module.Check(Framework, version) != nil) {
		return fmt.Errorf("expected a pinned Go module version, got %q", version)
	}
	if err := os.Mkdir(root, 0755); err != nil {
		return fmt.Errorf("choose a new directory: %w", err)
	}
	return fs.WalkDir(sources, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if !st.includes(path) || (version != "" && !strings.HasPrefix(path, "templates/") && !strings.HasPrefix(path, "scaffold/")) {
			return nil
		}
		data, err := sources.ReadFile(path)
		if err != nil {
			return err
		}
		target := "framework/" + path
		if path == "runtime.mod" {
			target = "framework/go.mod"
			data = append(data, st.requirements()...)
		}
		if path == "LICENSE.hyperf" {
			target = "framework/LICENSE.hyperf"
		}
		if s, ok := strings.CutPrefix(path, "scaffold/"); ok {
			target = strings.TrimSuffix(s, ".tmpl")
			data, err = st.render(path, data)
			if err != nil {
				return err
			}
		} else if s, ok := strings.CutPrefix(path, "templates/"); ok {
			target = strings.TrimSuffix(s, ".tmpl")
			data = bytes.ReplaceAll(data, []byte("{{module}}"), []byte(name))
			if target == "go.mod" && version != "" {
				data = []byte(fmt.Sprintf("module %s\n\ngo 1.26.0\n\nrequire %s %s\n", name, Framework, version))
			}
		}
		if !strings.HasPrefix(target, "framework/") && strings.HasSuffix(target, ".go") {
			data, err = format.Source(data)
			if err != nil {
				return fmt.Errorf("%s: %w", target, err)
			}
		}
		target = filepath.Join(root, target)
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}
