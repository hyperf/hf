package clients_test

import (
	"testing"

	"example.org/aopclients/genquery"
	"example.org/aopclients/model"
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/jmoiron/sqlx"
	"gorm.io/driver/sqlite"
	"gorm.io/gen"
	"gorm.io/gorm"
)

var (
	_ = aop.Weave((*sqlx.DB).NamedExecContext, aop.WithRequireContext(), aop.WithRequireError(), aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*sqlx.DB).GetContext, aop.WithRequireContext(), aop.WithRequireError(), aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*sqlx.DB).SelectContext, aop.WithRequireContext(), aop.WithRequireError(), aop.WithAspect(aop.Func(probe.Trace)))

	// GORM Gen: weave generated exported Query, unexported strongly-typed itemDo,
	// and gorm.io/gen's own (*gen.DO).Count (promoted onto itemDo).
	_ = aop.Weave((*genquery.Query).WithContext, aop.WithRequireContext(), aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave(
		aop.Match("itemDo.Create", "itemDo.Find").In("example.org/aopclients/genquery"),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave(
		aop.Match("itemDo.First").In("example.org/aopclients/genquery"),
		aop.WithAspect(aop.Func(probe.RewriteItem)),
	)
	_ = aop.Weave((*gen.DO).Count, aop.WithRequireError(), aop.WithAspect(aop.Func(probe.Trace)))
)

func TestSQLX(t *testing.T) {
	expectCalls(t, "NamedExecContext", "GetContext", "SelectContext")
	db, err := sqlx.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NamedExecContext(ctx, "INSERT INTO items (id, name) VALUES (:id, :name)", map[string]any{"id": 1, "name": "alpha"}); err != nil {
		t.Fatal(err)
	}
	var one string
	if err := db.GetContext(ctx, &one, "SELECT name FROM items WHERE id = ?", 1); err != nil || one != "alpha" {
		t.Fatalf("sqlx GetContext = %q, %v", one, err)
	}
	var all []string
	if err := db.SelectContext(ctx, &all, "SELECT name FROM items ORDER BY id"); err != nil || len(all) != 1 || all[0] != "alpha" {
		t.Fatalf("sqlx SelectContext = %v, %v", all, err)
	}
}

func TestGORMGen(t *testing.T) {
	// AutoMigrate invokes gorm.DB.Exec and Find invokes gorm.DB.Find from clients_test.go.
	expectCalls(t, "Exec", "WithContext", "Create", "WithContext", "First", "WithContext", "Find", "Find", "WithContext", "Count")
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&model.Item{}); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	q := genquery.Use(db)
	if err := q.WithContext(ctx).Item.Create(&model.Item{ID: 1, Name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	got, err := q.WithContext(ctx).Item.Where(q.Item.Name.Eq("alpha")).First()
	if err != nil {
		t.Fatal(err)
	}
	wantName := "alpha"
	if *mode == "woven" {
		wantName = "woven:alpha"
	}
	if got.Name != wantName {
		t.Fatalf("gorm/gen First().Name = %q, want %q", got.Name, wantName)
	}
	items, err := q.WithContext(ctx).Item.Find()
	if err != nil || len(items) != 1 || items[0].Name != "alpha" {
		t.Fatalf("gorm/gen Find() = %+v, %v", items, err)
	}
	count, err := q.WithContext(ctx).Item.Count()
	if err != nil || count != 1 {
		t.Fatalf("gorm/gen Count() = %d, %v", count, err)
	}
}
