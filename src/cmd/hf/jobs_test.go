package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	bundle "github.com/hyperf/hf/src"
)

func TestQueueStarterRedisClient(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	// Prime the module cache using the project's pinned versions and checksums.
	if _, err := goOutput(".", "list", "-mod=readonly", "-deps", "../../components/queue"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	t.Setenv("GONOPROXY", "none")
	root := filepath.Join(t.TempDir(), "jobs")
	if err := run([]string{"new", "--with", "queue", root, "example.org/jobs"}); err != nil {
		t.Fatal(err)
	}
	// Run the starter's default TestApp and a second assembly with overrides.
	const probe = `package main

import (
	"testing"
	"time"

	"example.org/jobs/wired"
	"github.com/hyperf/hf/src/di"
	"github.com/hyperf/hf/src/queue/redisstream"
	"github.com/redis/go-redis/v9"
)

func TestQueueOptions(t *testing.T) {
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CONFIG_DIR", "config")
	t.Setenv("HF_CFG__REDIS__USERNAME", "worker")
	t.Setenv("HF_CFG__REDIS__PASSWORD", "test-only")
	t.Setenv("HF_CFG__REDIS__MAX_RETRIES", "-1")
	t.Setenv("HF_CFG__REDIS__READ_TIMEOUT", "4s")
	t.Setenv("HF_CFG__REDIS__WRITE_TIMEOUT", "5s")
	t.Setenv("HF_CFG__REDIS__POOL_SIZE", "7")
	app, err := wired.Build()
	if err != nil { t.Fatal(err) }
	defer func() { if err := app.Close(); err != nil { t.Error(err) } }()
	if _, err := di.Get[*redisstream.Driver](app.Container); err != nil { t.Fatal(err) }
	client, err := di.Get[*redis.Client](app.Container)
	if err != nil { t.Fatal(err) }
	opts := client.Options()
	// go-redis normalizes MaxRetries=-1 to zero additional attempts.
	if opts.Username != "worker" || opts.Password != "test-only" || opts.MaxRetries != 0 || opts.PoolSize != 7 ||
		opts.ReadTimeout != 4*time.Second || opts.WriteTimeout != 5*time.Second {
		t.Fatal("Redis overrides did not reach the queue starter's standalone client")
	}
}
`
	if err := os.WriteFile(filepath.Join(root, "queue_test.go"), []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-mod=readonly", ".")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("queue starter: %v\n%s", err, out)
	}
}

func TestJobScaffold(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	root := filepath.Join(t.TempDir(), "shop")
	if err := bundle.Create(root, "example.org/shop"); err != nil {
		t.Fatal(err)
	}
	modules := filepath.Join(root, "modules")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	missing := func(name string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(modules, name)); !os.IsNotExist(err) {
			t.Fatalf("left %s: %v", name, err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		must(err)
		return data
	}
	must(run([]string{"generate", root}))
	manifest, assembly := filepath.Join(root, "wired", "manifest.json"), filepath.Join(root, "wired", "zz_hyperf.gen.go")
	before, code := read(manifest), read(assembly)
	unchanged := func() {
		t.Helper()
		if !bytes.Equal(before, read(manifest)) || !bytes.Equal(code, read(assembly)) {
			t.Fatal("changed previous assembly")
		}
	}
	hfjobs := filepath.Join(modules, "hfjobs")
	must(os.Mkdir(hfjobs, 0755))
	marker := filepath.Join(hfjobs, "notes.txt")
	must(os.WriteFile(marker, []byte("user"), 0600))
	if err := run([]string{"make", "job", "letter", root}); err == nil || !strings.Contains(err.Error(), "hfjobs") {
		t.Fatal("expected occupied hfjobs to block generation", err)
	}
	missing("job_letter")
	missing("hfjobs/entry.go")
	unchanged()
	if string(read(marker)) != "user" {
		t.Fatal("lost user file")
	}
	must(os.Rename(hfjobs, filepath.Join(modules, "zuser")))
	// Discover the conflict after resolving the missing registry. Both
	// scaffold directories must disappear on a failed second compile.
	user := filepath.Join(modules, "zuser", "entry.go")
	must(os.WriteFile(user, []byte(`package zuser
import "context"
//hyperf:command job letter
func Existing(context.Context,[]string)(string,error){return "",nil}
`), 0644))
	if err := run([]string{"make", "job", "letter", root}); err == nil || !strings.Contains(err.Error(), "duplicate command") {
		t.Fatal("expected command conflict", err)
	}
	missing("job_letter")
	missing("hfjobs")
	unchanged()
	// A custom registry is shared without adding the default provider.
	must(os.WriteFile(user, []byte(`package zuser
import "github.com/hyperf/hf/src/queue"
//hyperf:provide
func Custom() *queue.Registry {return new(queue.Registry)}
`), 0644))
	for _, kind := range []string{"job", "consumer", "command"} {
		must(run([]string{"make", kind, "letter", root}))
		missing("hfjobs")
	}
	must(run([]string{"check", root}))
	if !bytes.Contains(read(manifest), []byte("zuser.Custom")) {
		t.Fatal("missing custom provider")
	}
}
