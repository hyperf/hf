package mysqlsession_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"

	"github.com/hyperf/hf/poolguard/mysqlsession"
)

func TestNoDriverRegistration(t *testing.T) {
	if slices.Contains(sql.Drivers(), "mysql") {
		t.Fatal("importing mysqlsession registered the MySQL driver")
	}
}

// Keep the variable on the connection, as MySQL does across pool checkouts.
type connector struct{ opened int }

func (c *connector) Driver() driver.Driver { return nil }
func (c *connector) Connect(context.Context) (driver.Conn, error) {
	c.opened++
	return &conn{}, nil
}

type conn struct{ tenant string }

func (*conn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*conn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (*conn) Close() error                        { return nil }
func (c *conn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	switch q {
	case "SET @tenant = ?":
		c.tenant = args[0].Value.(string)
	case "SET @tenant = NULL":
		c.tenant = ""
	case "check tenant":
		if args[0].Value != c.tenant {
			return nil, errors.New("unexpected tenant")
		}
	default:
		return nil, errors.New("unexpected statement")
	}
	return driver.RowsAffected(1), nil
}

func TestTenantReuseAndDiscard(t *testing.T) {
	ctx := t.Context()
	source := new(connector)
	db := sql.OpenDB(source)
	defer db.Close()
	db.SetMaxOpenConns(1)
	aborted := errors.New("abort tenant work")
	for _, want := range []error{nil, aborted} {
		err := mysqlsession.WithTenant(ctx, db, "shop", func(s mysqlsession.Session) error {
			if _, err := s.ExecContext(ctx, "check tenant", "shop"); err != nil {
				t.Fatal(err)
			}
			return want
		})
		if !errors.Is(err, want) {
			t.Fatalf("callback returned %v, got %v", want, err)
		}
		if db.Stats().InUse != 0 {
			t.Fatal("tenant connection still checked out")
		}
		if _, err := db.ExecContext(ctx, "check tenant", ""); err != nil {
			t.Fatal(err)
		}
		if want == nil && source.opened != 1 || want != nil && source.opened != 2 {
			t.Fatalf("callback returned %v, pool opened %d connections", want, source.opened)
		}
	}
}
