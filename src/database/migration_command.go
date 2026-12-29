package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var errHistoryNotFound = errors.New("database: migration history table not found or not visible")

// MigrationCommand runs one explicitly registered application command against
// a trusted, nonempty migration plan. The application supplies the command name,
// dialect, history table and plan. Only args come from the command line.
// migrate status is read-only. migrate and migrate rollback require --confirm.
// Report only known errors to the console, never driver text, SQL or credentials.
func (d *Database) MigrationCommand(ctx context.Context, dialect Dialect, history string, plan []Migration, command string, args []string) (string, error) {
	switch command {
	case "migrate status":
		if len(args) != 0 {
			return "", errors.New("usage: migrate status")
		}
	case "migrate", "migrate rollback":
		if len(args) != 1 || args[0] != "--confirm" {
			return "", fmt.Errorf("usage: %s --confirm", command)
		}
	default:
		return "", errors.New("database: unknown migration command")
	}
	if d == nil || d.DB == nil || ctx == nil || len(plan) == 0 {
		return "", errors.New("database: migration command requires a pool, context and nonempty plan")
	}
	var err error
	if dialect == MySQL {
		err = validatePlan(history, plan)
	} else {
		err = transactionalPlan(dialect, history, plan)
	}
	if err != nil {
		return "", errors.New("database: invalid migration dialect, history table or plan")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	switch command {
	case "migrate status":
		n, readErr := d.appliedMigrations(ctx, dialect, history, plan)
		if readErr != nil {
			return "", commandMigrationError(readErr, true)
		}
		lines := make([]string, len(plan))
		for i, m := range plan {
			state := "pending"
			if i < n {
				state = "applied"
			}
			lines[i] = fmt.Sprintf("%d %s", m.Version, state)
		}
		return strings.Join(lines, "\n"), nil
	case "migrate":
		err = d.MigrateFor(ctx, dialect, history, plan)
	case "migrate rollback":
		err = d.RollbackFor(ctx, dialect, history, plan)
	}
	if err != nil {
		return "", commandMigrationError(err, false)
	}
	return command + " complete", nil
}

// Check visibility and read the validated prefix on a single connection.
// Absence or a read failure must never be interpreted as an empty history.
func (d *Database) appliedMigrations(ctx context.Context, dialect Dialect, history string, plan []Migration) (int, error) {
	c, err := d.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	var query string
	name := history
	switch dialect {
	case MySQL:
		query = "SELECT IF(DATABASE() IS NULL, NULL, EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?))"
	case PostgreSQL:
		query = "SELECT pg_catalog.to_regclass($1) IS NOT NULL"
		name = dialect.quote(history)
	case SQLite:
		query = "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=? COLLATE NOCASE)"
	}
	var visible bool
	if err := c.QueryRowContext(ctx, query, name).Scan(&visible); err != nil {
		return 0, err
	}
	if !visible {
		return 0, errHistoryNotFound
	}
	return prefix(ctx, c, dialect.quote(history), plan)
}

func commandMigrationError(err error, readOnly bool) error {
	for _, known := range []error{errHistoryNotFound, ErrDirty, ErrDrift, ErrIrreversible, ErrMigrationBusy} {
		if errors.Is(err, known) {
			return known
		}
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			if readOnly {
				return cause
			}
			return fmt.Errorf("database: check migration history and schema before retrying: %w", cause)
		}
	}
	if readOnly {
		return errors.New("database: unable to read migration history")
	}
	return errors.New("database: migration outcome unconfirmed, check history and schema before retrying")
}
