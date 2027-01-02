package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorProjectProfiles(t *testing.T) {
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("HF_ENV", "local")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	const dir = "example"
	root := filepath.Join(parent, dir)
	invokeJSON(t, parent, "", "new", "--json", "--preset", "minimal", dir)
	t.Setenv("HF_SECRETS_DIR", filepath.Join(root, "mounted"))
	planMust(t, os.Mkdir(filepath.Join(root, "mounted"), 0700))
	writeTestFile(t, root, "mounted/mailer.token", privateDiagnostic)
	for _, base := range []string{root, parent} {
		planMust(t, os.Mkdir(filepath.Join(base, "profiles"), 0700))
		writeTestFile(t, base, "profiles/app.json", `{"mailer":{"token":""},"hf_deployment":{"drain_delay":"0s","termination_grace":"30s","secret_files":["mailer.token"]}}`)
	}
	writeTestFile(t, root, "profiles/local.json", "{}")
	writeTestFile(t, parent, "profiles/local.json", privateDiagnostic)
	t.Setenv("HF_CONFIG_DIR", "profiles")
	invokeJSON(t, root, "", "doctor", "--json", ".")
	data := invokeJSON(t, parent, "", "doctor", "--json", dir)
	if data["dir"] != dir || data["profile_source"] != "project_relative" {
		t.Fatal("doctor did not identify the project and profile source")
	}
	writeTestFile(t, root, "profiles/local.json", privateDiagnostic)
	writeTestFile(t, parent, "profiles/local.json", "{}")
	invokeJSON(t, parent, "invalid_configuration", "doctor", "--json", dir)
	t.Chdir(parent)
	var out bytes.Buffer
	report := &projectOutput{text: &out}
	if err := report.doctor(dir); err == nil || strings.Contains(out.String()+err.Error(), privateDiagnostic) {
		t.Fatal("doctor ignored project error or disclosed a private value")
	}
	t.Setenv("HF_CONFIG_DIR", filepath.Join(parent, "profiles"))
	out.Reset()
	planMust(t, report.doctor(dir))
	if !strings.Contains(out.String(), "source absolute") {
		t.Fatal("doctor did not identify the absolute profile source")
	}
	if strings.Contains(out.String(), privateDiagnostic) || strings.Contains(out.String(), parent) {
		t.Fatal("doctor disclosed a mounted path or value")
	}
}

func TestProjectPrivateInputs(t *testing.T) {
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	root, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	writeTestFile(t, root, "go.mod", "module example.org/embed\n\ngo 1.26.0\n")
	for _, name := range []string{"profiles", "keys", "profiles-extra"} {
		planMust(t, os.Mkdir(filepath.Join(root, name), 0700))
		writeTestFile(t, root, name+"/fixture.json", privateDiagnostic)
	}
	check := func(t *testing.T, profile, secrets string) {
		t.Helper()
		t.Setenv("HF_CONFIG_DIR", profile)
		t.Setenv("HF_SECRETS_DIR", secrets)
		files, err := devInputs(root)
		planMust(t, err)
		if _, ok := files[filepath.Join(root, "profiles/fixture.json")]; !ok {
			t.Fatal("selected profile was not watched")
		}
		for _, dir := range []string{"profiles", "keys", "profiles-extra"} {
			writeTestFile(t, root, "main.go", "package main\nimport _ \"embed\"\n//go:embed "+dir+"/fixture.json\nvar probe string\nfunc main(){}\n")
			ov, err := checkBuildInputs(root, false)
			if ov != nil {
				ov.Close()
			}
			if dir == "profiles-extra" {
				planMust(t, err)
			} else if err == nil || !strings.Contains(err.Error(), "must not be embedded") {
				t.Errorf("embedding %s: %v", dir, err)
			}
		}
		dst := filepath.Join(t.TempDir(), "preview")
		_, err = projectFiles(root, dst)
		planMust(t, err)
		for _, name := range []string{"profiles", "keys", "active", "mounted"} {
			if _, err := os.Lstat(filepath.Join(dst, name)); !os.IsNotExist(err) {
				t.Fatal("private input copied", name)
			}
		}
		if _, err := os.Stat(filepath.Join(dst, "profiles-extra/fixture.json")); err != nil {
			t.Fatal("unrelated build input missing", err)
		}
	}
	t.Run("relative", func(t *testing.T) { check(t, "profiles", filepath.Join(root, "keys")) })
	t.Run("absolute", func(t *testing.T) { check(t, filepath.Join(root, "profiles"), filepath.Join(root, "keys")) })
	t.Run("aliases", func(t *testing.T) {
		if err := os.Symlink("profiles", filepath.Join(root, "active")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		planMust(t, os.Symlink("keys", filepath.Join(root, "mounted")))
		check(t, "active", filepath.Join(root, "mounted"))
	})
}

func TestRuntimeInputBoundaries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	t.Setenv("HF_SECRETS_DIR", "")
	for _, profile := range []string{".", ".."} {
		t.Setenv("HF_CONFIG_DIR", profile)
		if _, err := privateInputs(root); err == nil {
			t.Errorf("unsafe preview at %q", profile)
		}
	}
	t.Setenv("HF_CONFIG_DIR", "config")
	t.Setenv("HF_SECRETS_DIR", "relative")
	if _, err := privateInputs(root); err == nil {
		t.Error("accepted relative HF_SECRETS_DIR")
	}
	t.Setenv("HF_SECRETS_DIR", filepath.Dir(root))
	if _, err := privateInputs(root); err == nil {
		t.Error("allowed the entire source tree to be copied from a secrets directory")
	}
}

func TestProfileSymlinkParent(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	root := filepath.Join(parent, "app")
	for _, dir := range []string{"nested", "profiles", "app/profiles"} {
		planMust(t, os.MkdirAll(filepath.Join(parent, dir), 0700))
	}
	if err := os.Symlink("../nested", filepath.Join(root, "via")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeTestFile(t, parent, "profiles/app.json", "{}")
	writeTestFile(t, parent, "profiles/local.json", `{"selected":"sibling"}`)
	writeTestFile(t, root, "profiles/local.json", privateDiagnostic)
	t.Setenv("HF_ENV", "local")
	t.Setenv("HF_CONFIG_DIR", "via/../profiles")
	t.Setenv("HF_SECRETS_DIR", "")
	for _, name := range []string{"config", "secrets"} {
		planMust(t, os.Symlink(name, filepath.Join(root, name)))
	}
	values, _, err := loadProjectProfile(root)
	planMust(t, err)
	if values["selected"] != "sibling" {
		t.Fatal("loaded the wrong profile")
	}
	files, err := devInputs(root)
	planMust(t, err)
	if _, ok := files[filepath.Join(parent, "profiles/local.json")]; !ok {
		t.Fatal("cleaning the relative path before following the link picked the wrong profile")
	}
	t.Setenv("HF_CONFIG_DIR", "config")
	if _, _, err := loadProjectProfile(root); err == nil || strings.Contains(err.Error(), parent) {
		t.Fatal("accepted a cyclic profile link or disclosed its path")
	}
}

func TestBuildRuntimeDependencyLink(t *testing.T) {
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("HF_SECRETS_DIR", "")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	planMust(t, err)
	root, dep := filepath.Join(parent, "app"), filepath.Join(parent, "data")
	planMust(t, os.Mkdir(root, 0700))
	planMust(t, os.Mkdir(dep, 0700))
	if err := os.Symlink("../data", filepath.Join(root, "current")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeTestFile(t, root, "go.mod", "module example.org/app\n\ngo 1.26.0\n\nrequire example.org/data v0.0.0\n\nreplace example.org/data => ./current\n")
	writeTestFile(t, root, "main.go", "package main\nimport _ \"example.org/data\"\nfunc main(){}\n")
	writeTestFile(t, dep, "go.mod", "module example.org/data\n\ngo 1.26.0\n")
	// The selected profile is outside the module. Also preserve protection
	// for .env files reached through a module-local dependency path.
	for _, test := range []struct{ profile, file string }{{"../data", "local.json"}, {"config", ".env"}} {
		t.Setenv("HF_CONFIG_DIR", test.profile)
		writeTestFile(t, dep, test.file, privateDiagnostic)
		writeTestFile(t, dep, "data.go", "package data\nimport _ \"embed\"\n//go:embed "+test.file+"\nvar probe string\n")
		if _, err := checkBuildInputs(root, false); err == nil || !strings.Contains(err.Error(), "must not be embedded") {
			t.Fatalf("embedding %s via dependency link: %v", test.file, err)
		}
	}
}
