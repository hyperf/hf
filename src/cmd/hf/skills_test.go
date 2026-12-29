package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/src/internal/skills"
	"golang.org/x/mod/sumdb/dirhash"
)

func TestSkillsSyntax(t *testing.T) {
	for _, arg := range []string{"", "install --offline -g --agent claude", "update --check --json", "install --version=1.0.0", "uninstall --global --dry-run", "update --rollback"} {
		if _, err := parseSkills(strings.Fields(arg)); err != nil {
			t.Errorf("%s: %v", arg, err)
		}
	}
	for _, arg := range []string{"upgrade", "install --json --json", "install --global -g", "update --version=dev", "update --agent unknown", "install --version", "install --check", "update --rollback --check", "install --rollback", "uninstall --offline", "--dry-run", "update --version 1.0.0 --rollback", "install --from --offline", "update --force", "--agent a/b", "install --global=yes"} {
		if _, err := parseSkills(strings.Fields(arg)); err == nil {
			t.Errorf("accepted %q", arg)
		}
	}
	for _, name := range []string{"skills", "skills install", "skills uninstall", "skills update"} {
		var out bytes.Buffer
		if err := writeHelp(&out, strings.Fields(name)); err != nil || !strings.Contains(out.String(), "hf "+name) {
			t.Fatal(out.String(), err)
		}
	}
}

func skillHome(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	for _, key := range []string{"HF_SKILLS_INDEX", "HF_SKILLS_PUBLIC_KEY", "HF_SKILLS_TOKEN"} {
		t.Setenv(key, "")
	}
	return dir
}

func skillsCommand(t *testing.T, client *http.Client, fail bool, args ...string) skillReport {
	t.Helper()
	var out bytes.Buffer
	err := runSkills(t.Context(), &out, append(args, "--json"), client)
	if (err != nil) != fail {
		t.Fatalf("%v: err=%v, stdout=%.240s", args, err, out.String())
	}
	var got skillReport
	if e := json.Unmarshal(out.Bytes(), &got); e != nil {
		t.Fatal(args, e, err, out.String())
	}
	if fail && got.Status != "error" {
		t.Errorf("expected JSON error: %+v", got)
	}
	return got
}

func TestSkillsScopes(t *testing.T) {
	home := skillHome(t)
	project := t.TempDir()
	sub := filepath.Join(project, "modules", "orders")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	skillsCommand(t, nil, true, "install")
	mod := []byte("module example.org/app\n\ngo 1.26.0\nrequire github.com/hyperf/hf v1.0.0\n")
	if err := os.WriteFile(filepath.Join(project, "go.mod"), mod, 0644); err != nil {
		t.Fatal(err)
	}
	if got := skillsCommand(t, nil, false, "install", "--dry-run"); len(got.Changes) != 96 {
		t.Fatal("bad plan", len(got.Changes))
	}
	if _, err := os.Stat(filepath.Join(project, ".agents")); !os.IsNotExist(err) {
		t.Fatal("preview wrote files")
	}
	got := skillsCommand(t, nil, false, "install")
	if got.InstalledVersion != "1.0.1" || got.Scope != "project" || len(got.Names) != 48 {
		t.Fatal(got)
	}
	if len(skillsCommand(t, nil, false, "install", "--offline").Changes) != 0 {
		t.Fatal("not idempotent")
	}
	skillsCommand(t, nil, false, "install", "--agent", "claude", "-g")
	globalPath := filepath.Join(home, ".claude", "skills", "hf-project", "SKILL.md")
	if _, err := os.Stat(globalPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module example.org/inner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	skillsCommand(t, nil, true, "uninstall")
	t.Chdir(project)
	skillsCommand(t, nil, false, "uninstall")
	skillsCommand(t, nil, false, "uninstall")
	if _, err := os.Stat(globalPath); err != nil {
		t.Fatal("project operation touched global scope", err)
	}
	skillsCommand(t, nil, false, "uninstall", "--agent=claude", "--global")
	if data, err := os.ReadFile("go.mod"); err != nil || !bytes.Equal(data, mod) {
		t.Fatal("modified application")
	}
}

func TestSkillsOnline(t *testing.T) {
	home := skillHome(t)
	t.Chdir(t.TempDir())
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := skills.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	b.Version = "1.1.0"
	key := "hf-http/SKILL.md"
	b.Files[key] = append(b.Files[key], []byte("\nUpdated instructions.\n")...)
	archive, err := skills.BuildArchive(b)
	if err != nil {
		t.Fatal(err)
	}
	idx := skills.Index{Format: skills.IndexFormat, Sequence: 4, Expires: time.Now().UTC().Add(time.Hour), Releases: []skills.Release{{Version: b.Version, MinProtocol: 1, MaxProtocol: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), Size: int64(len(archive)), Notes: "test"}}}
	signed, err := skills.SignIndex(idx, priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			w.Write(signed)
		case "/hf-skills-1.1.0.zip":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	skillsCommand(t, nil, false, "install", "-g", "--offline")
	t.Setenv("HF_SKILLS_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	t.Setenv("HF_SKILLS_INDEX", srv.URL+"/index.json")
	client := srv.Client()
	if got := skillsCommand(t, client, false, "update", "--check", "-g"); !got.UpdateAvailable || got.TargetVersion != "1.1.0" {
		t.Fatal(got)
	}
	if got := skillsCommand(t, client, false, "update", "--dry-run", "-g"); len(got.Changes) != 1 {
		t.Fatal(got)
	}
	if got := skillsCommand(t, client, false, "update", "-g"); got.InstalledVersion != "1.1.0" {
		t.Fatal(got)
	}
	path := filepath.Join(home, ".agents", "skills", key)
	if body, err := os.ReadFile(path); err != nil || !bytes.Equal(body, b.Files[key]) {
		t.Fatal("upgrade mismatch", err)
	}
	srv.Close()
	skillsCommand(t, client, true, "update", "-g")
	if got := skillsCommand(t, nil, false, "update", "-g", "--rollback"); got.InstalledVersion != "1.0.1" {
		t.Fatal(got)
	}
	if got := skillsCommand(t, nil, false, "update", "-g", "--offline"); got.InstalledVersion != "1.1.0" {
		t.Fatal(got)
	}
	if err := os.WriteFile(path, []byte("personal changes"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := skillsCommand(t, nil, true, "uninstall", "-g"); len(got.Conflicts) == 0 {
		t.Fatal("missing conflicts")
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "personal changes" {
		t.Fatal("lost user edits")
	}
}

func TestSkillsModuleArchive(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hf.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	prefix := "github.com/hyperf/hf@v1.2.0/src/internal/skills/"
	for path, contents := range map[string]string{"catalog.version": "1.2.0\n", "catalog/hf-demo/SKILL.md": "---\nname: hf-demo\ndescription: example\n---\n\nTest.", "elsewhere/go.go": "package unused"} {
		w, err := z.Create(prefix + path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Fprint(w, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	sum, err := dirhash.HashZip(file, dirhash.Hash1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := moduleSkills(file, "v1.2.0", sum)
	if err != nil || len(got.Files) != 1 || got.Version != "1.2.0" {
		t.Fatal(got, err)
	}
	if _, err := moduleSkills(file, "v1.2.0", "h1:tampered"); err == nil {
		t.Fatal("bad sum accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := onlineModuleSkills(ctx); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSkillsPinAndProjectLock(t *testing.T) {
	home := skillHome(t)
	t.Chdir(home)
	if err := os.WriteFile("go.mod", []byte("module github.com/hyperf/hf\n"), 0644); err != nil {
		t.Fatal(err)
	}
	skillsCommand(t, nil, true, "install")
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("go.mod", []byte("module github.com/hyperf/hf\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if !skillsCommand(t, nil, false, "install", "--version", "1.0.1", "--offline").Pinned {
		t.Fatal("missing version pin")
	}
	if got := skillsCommand(t, nil, false, "update"); got.Status != "pinned" {
		t.Fatal(got)
	}
	skillsCommand(t, nil, true, "update", "--from", "untrusted")
	lock, err := os.ReadFile(".agents/skills/.hf-skills.json")
	if err != nil {
		t.Fatal(err)
	}
	copyDir := t.TempDir()
	t.Chdir(copyDir)
	if err := os.MkdirAll(".agents/skills", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module github.com/hyperf/hf\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".agents/skills/.hf-skills.json", lock, 0644); err != nil {
		t.Fatal(err)
	}
	got := skillsCommand(t, nil, false, "install", "--offline")
	if !got.Pinned || len(got.Names) != 48 || len(got.Changes) != 96 {
		t.Fatalf("incorrect lock restoration %v %d %d", got.Pinned, len(got.Names), len(got.Changes))
	}
}

func TestSkillsFromSignedFile(t *testing.T) {
	skillHome(t)
	t.Chdir(t.TempDir())
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := skills.Bundle{Version: "1.2.3", Files: map[string][]byte{"hf-demo/SKILL.md": []byte("---\nname: hf-demo\ndescription: demo\n---\n\nExample.\n")}}
	data, err := skills.BuildArchive(b)
	if err != nil {
		t.Fatal(err)
	}
	index, err := skills.SignIndex(skills.Index{Format: skills.IndexFormat, Sequence: 1, Expires: time.Now().UTC().Add(time.Hour),
		Releases: []skills.Release{{Version: b.Version, MinProtocol: 1, MaxProtocol: 1, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := skills.Offline(index, b.Version, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("test.hfskills", raw, 0600); err != nil {
		t.Fatal(err)
	}
	skillsCommand(t, nil, true, "install", "--from", "test.hfskills", "-g")
	t.Setenv("HF_SKILLS_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	got := skillsCommand(t, nil, false, "install", "--from", "test.hfskills", "-g")
	if got.InstalledVersion != b.Version || len(got.Names) != 1 {
		t.Fatal(got)
	}
	skillsCommand(t, nil, true, "install", "--offline", "-g")
	if got := skillsCommand(t, nil, false, "-g"); got.InstalledVersion != b.Version {
		t.Fatal("failed request affected installation")
	}
}
