// Package database registers a MySQL writer and optional read pools.
// These pools suppress raw driver logs, which can include endpoint addresses.
package database

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/hyperf/hf/src/database"
)

// HFConfigTemplate contains public, editable settings only.
const HFConfigTemplate = `{"max_open":16,"max_idle":4,"lifetime":"3m","idle_timeout":"0s"}`

//hyperf:config path=database
func ConfigProvider() map[string]any {
	return map[string]any{
		"dsn": "hf@tcp(127.0.0.1:3306)/hf", "max_open": 16, "max_idle": 4,
		"lifetime": "3m", "idle_timeout": "0s",
	}
}

// ConnectionDefaults is mounted separately so previously generated applications
// can still strictly decode ConfigProvider into Options.
//
//hyperf:config path=database
func ConnectionDefaults() map[string]any {
	return map[string]any{
		"write_addrs": "", "read_addrs": "", "dial_timeout": "", "read_timeout": "", "write_timeout": "",
	}
}

// Options is the original single-DSN configuration.
type Options struct {
	DSN         string        `config:"dsn"`
	MaxOpen     int           `config:"max_open"`
	MaxIdle     int           `config:"max_idle"`
	Lifetime    time.Duration `config:"lifetime"`
	IdleTimeout time.Duration `config:"idle_timeout"`
}

// Open creates a lazy writer. Explicit DSN timeouts take precedence over defaults.
func Open(opts *Options) (*sql.DB, func() error, error) {
	if opts == nil {
		return nil, nil, errConfig
	}
	return OpenWriter(&ConnectionOptions{
		DSN: opts.DSN, MaxOpen: opts.MaxOpen, MaxIdle: opts.MaxIdle, Lifetime: opts.Lifetime, IdleTimeout: opts.IdleTimeout,
	})
}

// ConnectionOptions shares DSN credentials, timeouts and limits across pools.
// Empty timeout strings inherit DSN values. "0s" disables the driver timeout.
//
//hyperf:options database
type ConnectionOptions struct {
	DSN          string        `config:"dsn"`
	MaxOpen      int           `config:"max_open"`
	MaxIdle      int           `config:"max_idle"`
	Lifetime     time.Duration `config:"lifetime"`
	IdleTimeout  time.Duration `config:"idle_timeout"`
	WriteAddrs   string        `config:"write_addrs"` // Ordered comma-separated alternatives.
	ReadAddrs    string        `config:"read_addrs"`  // Comma-separated pools: a:3306|b:3306 or round_robin(a:3306|b:3306).
	DialTimeout  string        `config:"dial_timeout"`
	ReadTimeout  string        `config:"read_timeout"`
	WriteTimeout string        `config:"write_timeout"`
}

// PoolOptions keeps *Options available to application providers.
//
//hyperf:provide
func PoolOptions(o *ConnectionOptions) *Options {
	return &Options{DSN: o.DSN, MaxOpen: o.MaxOpen, MaxIdle: o.MaxIdle, Lifetime: o.Lifetime, IdleTimeout: o.IdleTimeout}
}

// OpenWriter owns the single writer pool, regardless of the endpoint count.
//
//hyperf:provide
func OpenWriter(opts *ConnectionOptions) (*sql.DB, func() error, error) {
	if opts == nil {
		return nil, nil, errConfig
	}
	var addrs []string
	if opts.WriteAddrs != "" {
		addrs = strings.Split(opts.WriteAddrs, ",")
	}
	db, err := openPool(opts, addrs, false)
	if err != nil {
		return nil, nil, err
	}
	return db, db.Close, nil
}

func openPool(o *ConnectionOptions, addrs []string, roundRobin bool) (*sql.DB, error) {
	connector, err := newConnector(o, addrs)
	if err != nil {
		return nil, err
	}
	connector.roundRobin = roundRobin && len(connector.candidates) > 1
	db := sql.OpenDB(connector)
	err = database.ConfigurePool(db, database.PoolOptions{
		MaxOpen: o.MaxOpen, MaxIdle: o.MaxIdle, Lifetime: o.Lifetime, IdleTimeout: o.IdleTimeout,
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// OpenRouter borrows writer. Its callback owns only the reader pools.
//
//hyperf:provide
func OpenRouter(writer *sql.DB, opts *ConnectionOptions) (*database.Router, func() error, error) {
	return openRouter(writer, opts, openPool)
}

func openRouter(writer *sql.DB, opts *ConnectionOptions, open func(*ConnectionOptions, []string, bool) (*sql.DB, error)) (*database.Router, func() error, error) {
	if writer == nil || opts == nil {
		return nil, nil, errConfig
	}
	var readers []*sql.DB
	closeReaders := sync.OnceValue(func() error {
		var err error
		for i := len(readers) - 1; i >= 0; i-- {
			err = errors.Join(err, readers[i].Close())
		}
		return err
	})
	if opts.ReadAddrs != "" {
		for entry := range strings.SplitSeq(opts.ReadAddrs, ",") {
			hosts, roundRobin := strings.CutPrefix(strings.TrimSpace(entry), "round_robin(")
			if roundRobin {
				var ok bool
				hosts, ok = strings.CutSuffix(hosts, ")")
				if !ok {
					return nil, nil, errors.Join(errConfig, closeReaders())
				}
			}
			db, err := open(opts, strings.Split(hosts, "|"), roundRobin)
			if err != nil {
				return nil, nil, errors.Join(err, closeReaders())
			}
			readers = append(readers, db)
		}
	}
	router, err := database.NewRouter(writer, readers...)
	if err != nil {
		return nil, nil, errors.Join(err, closeReaders())
	}
	return router, closeReaders, nil
}
