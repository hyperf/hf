// Package products is the shop's small MySQL and Redis integration example.
// Schema changes are explicit CLI operations, never part of HTTP startup.
package products

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hyperf/hf/cache"
	"github.com/hyperf/hf/data/transaction"
	"github.com/hyperf/hf/database"
	"github.com/hyperf/hf/logger"
	"github.com/hyperf/hf/modelcache"
	"github.com/hyperf/hf/orm"
	"github.com/hyperf/hf/resource"
	"github.com/hyperf/hf/session"
	"github.com/hyperf/hf/stringable"
	"github.com/hyperf/hf/validation"
	"github.com/hyperf/hf/web"
)

type product struct {
	ID        string       `json:"id"`
	Title     string       `json:"title"`
	DeletedAt sql.NullTime `json:"-"`
}

var productID = regexp.MustCompile("^[1-9][0-9]{0,8}$")

type Catalog struct {
	db       *database.Database
	router   *database.Router
	model    orm.Model[product, string]
	pending  *modelcache.Invalidations
	memo     *modelcache.Model[product, string]
	cache    *cache.Store
	sessions *session.Manager
}

func NewCatalog(pool *sql.DB, rc *redis.Client) (*Catalog, error) {
	db, err := database.New(pool)
	if err != nil {
		return nil, err
	}
	repo, err := database.NewRepository(database.Model[product]{
		Table: "shop_products", Key: "id", Columns: []string{"title", "deleted_at"},
		Values: func(v product) []any { return []any{v.Title, v.DeletedAt} },
		Dest:   func(v *product) []any { return []any{&v.ID, &v.Title, &v.DeletedAt} },
	})
	if err != nil {
		return nil, err
	}
	store, err := cache.New(rc, "shop_products_v2")
	if err != nil {
		return nil, err
	}
	sessions, err := session.New(rc, session.Options{Namespace: "shop_products", Name: "__Host-shop", TTL: 15 * time.Minute})
	if err != nil {
		return nil, err
	}
	router, err := database.NewRouter(pool)
	if err != nil {
		return nil, err
	}
	identify := func(p product) string { return p.ID }
	memo, err := modelcache.New(store, time.Minute, identify, func(id string) string { return id })
	if err != nil {
		return nil, err
	}
	pending, err := modelcache.NewInvalidations(pool, "shop_product_invalidations", memo.Forget)
	if err != nil {
		return nil, err
	}
	model, err := orm.New(repo, orm.Options[product, string]{
		Key: identify, DeletedAt: "deleted_at",
		Deleted: func(p product) bool { return p.DeletedAt.Valid },
		Mark: func(p *product, at *time.Time) {
			p.DeletedAt = sql.NullTime{}
			if at != nil {
				p.DeletedAt = sql.NullTime{Time: *at, Valid: true}
			}
		},
	})
	if err != nil {
		return nil, err
	}
	return &Catalog{db: db, router: router, model: model, memo: memo, pending: pending, cache: store, sessions: sessions}, nil
}

//hyperf:provide
func ProductErrors() (*web.ExceptionChain, error) {
	factory, err := logger.New(map[string]logger.Channel{"stderr": {Writer: os.Stderr}})
	if err != nil {
		return nil, err
	}
	log, err := factory.Get("products", "stderr")
	if err != nil {
		return nil, err
	}
	fallback := web.JSONExceptions(log)
	return &web.ExceptionChain{func(r *http.Request, e error) (web.Response, bool) {
		if !strings.HasPrefix(r.URL.Path, "/products/") {
			return web.Response{}, false
		}
		switch {
		case errors.Is(e, sql.ErrNoRows):
			e = &web.HTTPError{Status: 404}
		case errors.Is(e, session.ErrConflict):
			e = &web.HTTPError{Status: 409}
		case errors.Is(e, cache.ErrLost):
			e = &web.HTTPError{Status: 503}
		}
		return fallback(r, e)
	}}, nil
}

//hyperf:command products-migrate
func Migrate(ctx context.Context, args []string, c *Catalog) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: products-migrate")
	}
	err := c.db.Migrate(ctx, "shop_product_migrations", []database.Migration{{
		Version: 1, Up: "CREATE TABLE shop_products (id INT UNSIGNED PRIMARY KEY, title VARCHAR(80) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		Down: "DROP TABLE shop_products",
	}, {
		Version: 2, Up: "ALTER TABLE shop_products ADD COLUMN deleted_at DATETIME(6) NULL",
		// Removing this column would make deleted rows visible again. No automatic Down.
	}, c.pending.Migration(3)})
	if err != nil {
		return "", err
	}
	return "ready", nil
}

//hyperf:command product-put
func Put(ctx context.Context, args []string, c *Catalog) (string, error) {
	if len(args) != 2 {
		return "", errors.New("usage: product-put ID TITLE")
	}
	p := product{ID: args[0], Title: stringable.Value(args[1]).Trim().String()}
	if err := validation.Validate(p,
		validation.Field{Path: "id", Rules: []validation.Rule{validation.Match(productID)}},
		validation.Field{Path: "title", Rules: []validation.Rule{validation.Required(), validation.Length(1, 80)}},
	); err != nil {
		return "", err
	}
	return c.change(ctx, p.ID, func(tx *transaction.Scope) error {
		// A tombstone is not a new product. Require an explicit restore.
		existing, err := c.model.WithDeleted().Find(ctx, tx, p.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return c.model.Create(ctx, tx, p)
		case err != nil:
			return err
		case existing.DeletedAt.Valid:
			return errors.New("product deleted: restore it first")
		default:
			return c.model.UpdateDirty(ctx, tx, existing, p)
		}
	})
}

//hyperf:command product-delete
func Delete(ctx context.Context, args []string, c *Catalog) (string, error) {
	if len(args) != 1 || !productID.MatchString(args[0]) {
		return "", errors.New("usage: product-delete ID")
	}
	return c.change(ctx, args[0], func(tx *transaction.Scope) error { return c.model.Delete(ctx, tx, args[0]) })
}

//hyperf:command product-restore
func Restore(ctx context.Context, args []string, c *Catalog) (string, error) {
	if len(args) != 1 || !productID.MatchString(args[0]) {
		return "", errors.New("usage: product-restore ID")
	}
	return c.change(ctx, args[0], func(tx *transaction.Scope) error { return c.model.Restore(ctx, tx, args[0]) })
}

func (c *Catalog) change(ctx context.Context, id string, apply func(*transaction.Scope) error) (string, error) {
	// This lease only reduces contention. Correctness still relies on the SQL
	// primary key and transaction. Never retry an ambiguous commit automatically.
	lease, err := c.cache.Acquire(ctx, id, 10*time.Second)
	if err != nil {
		return "", err
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = lease.Release(release)
	}()
	out := c.router.Session().Within(ctx, func(tx *transaction.Scope) error {
		if err := apply(tx); err != nil {
			return err
		}
		return c.pending.Enqueue(ctx, tx, id)
	})
	if out.Err != nil {
		return "", fmt.Errorf("product write (%s): %w", out.State, out.Err)
	}
	return id, nil
}

//hyperf:command product-cache-repair
func Repair(ctx context.Context, args []string, c *Catalog) (string, error) {
	if len(args) > 0 {
		return "", errors.New("usage: product-cache-repair")
	}
	n, err := c.pending.Replay(ctx, 100)
	return strconv.Itoa(n), err
}

//hyperf:route GET /products/{id}
func Show(r *http.Request, c *Catalog) (web.Response, error) {
	ctx, id := r.Context(), r.PathValue("id")
	if !productID.MatchString(id) {
		return web.Response{}, &web.HTTPError{Status: 422}
	}
	p, err := c.memo.Find(ctx, c.router.Session(), id, c.model.Find)
	if err != nil {
		return web.Response{}, err
	}
	s, err := c.sessions.Load(r)
	if err != nil {
		return web.Response{}, err
	}
	visits := 1
	if last, ok := s.Get("visits"); ok {
		i, err := strconv.Atoi(last)
		if err != nil || i < 1 {
			return web.Response{}, errors.New("invalid visit counter")
		}
		visits = i + 1
	}
	s.Set("visits", strconv.Itoa(visits))
	body := resource.One(p, func(p product) map[string]string { return map[string]string{"id": p.ID, "title": p.Title} })
	body.Meta = map[string]any{"visits": visits}
	res, err := web.JSON(200, body)
	if err != nil {
		return web.Response{}, err
	}
	res.Headers.Set("Cache-Control", "private, no-store")
	if err = s.Commit(ctx, &res, session.Save); err != nil {
		return web.Response{}, err
	}
	return res, nil
}
