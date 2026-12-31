package products_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hyperf/hf/cache"
	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/wired"
)

func TestCatalogBorrowsPool(t *testing.T) {
	// The full shop in wired deliberately loads MySQL for checkout. Inspect
	// the standalone catalog so that registration cannot mask a dependency.
	cmd := exec.Command("go", "list", "-mod=readonly", "-deps", ".")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("list catalog dependencies: %v: %s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		switch dep {
		case "github.com/hyperf/hf/data", "github.com/go-sql-driver/mysql":
			t.Errorf("catalog should use the caller's SQL pool without importing %s", dep)
		}
	}
}

func TestLiveProducts(t *testing.T) {
	if os.Getenv("M8_LIVE") != "1" && os.Getenv("M9_LIVE") != "1" {
		t.Skip("requires disposable MySQL and Redis")
	}
	ctx := t.Context()
	app, err := wired.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	}()
	db, err := di.Get[*sql.DB](app.Container)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := di.Get[*redis.Client](app.Container)
	if err != nil {
		t.Fatal(err)
	}
	store, err := cache.New(rc, "shop_products_v2")
	if err != nil {
		t.Fatal(err)
	}
	const id = "81771685"
	for range 2 {
		if v, e := app.Call(ctx, "products-migrate"); e != nil || v != "ready" {
			t.Fatal(v, e)
		}
	}
	// The live suite always uses a disposable, freshly initialized database.
	if _, e := db.ExecContext(ctx, "DELETE FROM shop_products WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	if err = store.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app.HTTP)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	visit := func(path string, code int, title string, count int) {
		t.Helper()
		resp, err := client.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != code {
			t.Fatalf("%s: %d %s %v", path, resp.StatusCode, b, err)
		}
		if path == "/unknown" {
			if string(b) != "Not Found" {
				t.Fatal("legacy response changed")
			}
			return
		}
		if resp.Header.Get("Content-Type") != "application/json" {
			t.Fatal("non-JSON response")
		}
		if code != 200 {
			var p struct{ Status int }
			if json.Unmarshal(b, &p) != nil || p.Status != code || len(resp.Cookies()) != 0 {
				t.Fatal("invalid error response", string(b))
			}
			return
		}
		want := fmt.Sprintf(`{"data":{"id":"%s","title":"%s"},"meta":{"visits":%d}}`, id, title, count)
		cookies := resp.Cookies()
		if string(b) != want || len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || resp.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("unexpected product: %s", b)
		}
	}
	client.Jar, _ = cookiejar.New(nil)
	path := "/products/" + id
	visit("/unknown", 404, "", 0)
	visit("/products/00", 422, "", 0)
	visit(path, 404, "", 0)
	if _, err = app.Call(ctx, "product-put", id, "   "); err == nil {
		t.Fatal("invalid title")
	}
	lease, err := store.Acquire(ctx, id, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.Call(ctx, "product-put", id, "blocked"); !errors.Is(err, cache.ErrBusy) {
		t.Fatal(err)
	}
	if err = lease.Release(ctx); err != nil {
		t.Fatal(err)
	}
	put := func(title string) {
		t.Helper()
		if v, e := app.Call(ctx, "product-put", id, title); e != nil || v != id {
			t.Fatal(v, e)
		}
		if _, hit, e := store.Get(ctx, id); e != nil || hit {
			t.Fatal("cache not invalidated", e)
		}
	}
	put(" 深圳 ")
	visit(path, 200, "深圳", 1)
	if _, hit, e := store.Get(ctx, id); !hit || e != nil {
		t.Fatal("no cache fill", e)
	}
	visit(path, 200, "深圳", 2)
	put("高州")
	visit(path, 200, "高州", 3)
	client.Jar, _ = cookiejar.New(nil)
	visit(path, 200, "高州", 1)
	if _, err = app.Call(ctx, "product-delete", id); err != nil {
		t.Fatal(err)
	}
	if _, hit, e := store.Get(ctx, id); hit || e != nil {
		t.Fatal("soft deletion did not evict", e)
	}
	visit(path, 404, "", 0)
	if _, err = app.Call(ctx, "product-put", id, "new"); err == nil {
		t.Fatal("tombstone recreated")
	}
	if _, err = app.Call(ctx, "product-restore", id); err != nil {
		t.Fatal(err)
	}
	visit(path, 200, "高州", 2)
	if _, err = app.Call(ctx, "product-restore", id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("unexpected restore", err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO shop_product_invalidations (event_id,cache_key) VALUES (UUID(),?)", id); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1", "0"} {
		if got, err := app.Call(ctx, "product-cache-repair"); err != nil || got != want {
			t.Fatal("repair", got, err)
		}
	}
	if _, hit, e := store.Get(ctx, id); hit || e != nil {
		t.Fatal("repair did not remove stale product", e)
	}
	t.Log("shop repair acknowledged one pending event, repeated repair empty")
	t.Log("product-delete evicted cache, hidden row refused put, product-restore returned original title")
	t.Log("schema applied twice, busy writer refused, SQL commit evicted cache, TLS sessions 1/2/3 and 1, legacy 404 preserved")
}
