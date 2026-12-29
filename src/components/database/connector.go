package database

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
)

// ErrConnect identifies an unavailable pool after connection attempts.
// Authentication and configuration failures do not match this sentinel.
var ErrConnect = errors.New("database: MySQL connection unavailable")

var errConfig = errors.New("invalid database configuration")

func parseConfig(o *ConnectionOptions) (*mysql.Config, error) {
	// Match the driver's last slash, then first question mark. Passwords can
	// contain both characters. ParseDSN itself loses explicit zero durations.
	_, query, _ := strings.Cut(o.DSN[strings.LastIndexByte(o.DSN, '/')+1:], "?")
	present := make(map[string]bool)
	for pair := range strings.SplitSeq(query, "&") {
		name, _, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		// This removed option panics in mysql v1.9.3.
		if name == "strict" {
			return nil, errConfig
		}
		present[name] = true
	}
	cfg, err := mysql.ParseDSN(o.DSN)
	if err != nil || cfg.DBName == "" {
		return nil, errConfig
	}
	// The driver can log raw network errors (including both addresses)
	// before Connect can sanitize them. Leave other pools' loggers alone.
	cfg.Logger = &mysql.NopLogger{}
	for _, t := range []struct {
		key, override string
		target        *time.Duration
		fallback      time.Duration
	}{
		{"timeout", o.DialTimeout, &cfg.Timeout, 2 * time.Second},
		{"readTimeout", o.ReadTimeout, &cfg.ReadTimeout, 5 * time.Second},
		{"writeTimeout", o.WriteTimeout, &cfg.WriteTimeout, 5 * time.Second},
	} {
		if t.override != "" {
			*t.target, err = time.ParseDuration(t.override)
		} else if !present[t.key] {
			*t.target = t.fallback
		}
		if err != nil || *t.target < 0 {
			return nil, errConfig
		}
	}
	return cfg, nil
}

type poolConnector struct {
	candidates []driver.Connector
	timeout    time.Duration
	roundRobin bool
	next       atomic.Uint64
}

func newConnector(o *ConnectionOptions, addrs []string) (*poolConnector, error) {
	cfg, err := parseConfig(o)
	if err != nil {
		return nil, err
	}
	c := &poolConnector{timeout: cfg.Timeout}
	if len(addrs) == 0 {
		one, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, errConfig
		}
		c.candidates = []driver.Connector{one}
		return c, nil
	}
	if cfg.Net != "tcp" && cfg.Net != "tcp4" && cfg.Net != "tcp6" {
		return nil, errConfig
	}
	for _, addr := range addrs {
		addr = strings.TrimSpace(addr)
		host, port, splitErr := net.SplitHostPort(addr)
		n, portErr := strconv.ParseUint(port, 10, 16)
		if splitErr != nil || host == "" || strings.ContainsAny(host, " \t\r\n/@,|()") || portErr != nil || n == 0 {
			return nil, errConfig
		}
		// NewConnector clones and normalizes the config. Re-resolve TLS by
		// name so the default server name follows the actual endpoint.
		cfg.Addr, cfg.TLS = addr, nil
		candidate, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, errConfig
		}
		c.candidates = append(c.candidates, candidate)
	}
	return c, nil
}

func (c *poolConnector) Driver() driver.Driver { return c.candidates[0].Driver() }

// Connect is the only place that selects an endpoint. Once returned, the
// driver's connection handles all SQL and transactions without a replay layer.
func (c *poolConnector) Connect(ctx context.Context) (driver.Conn, error) {
	budget := ctx
	if len(c.candidates) > 1 && c.timeout > 0 {
		var cancel context.CancelFunc
		budget, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	start := 0
	for i := range c.candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if budget.Err() != nil {
			break
		}
		// Advance once per physical connection, never for fallback attempts.
		// Keep i as the attempt number for the remaining-time calculation.
		if i == 0 && c.roundRobin {
			start = int((c.next.Add(1) - 1) % uint64(len(c.candidates)))
		}
		candidate := c.candidates[(start+i)%len(c.candidates)]
		attempt := budget
		var cancel context.CancelFunc
		if end, ok := budget.Deadline(); ok && i+1 < len(c.candidates) {
			attempt, cancel = context.WithTimeout(budget, time.Until(end)/time.Duration(len(c.candidates)-i))
		}
		conn, err := candidate.Connect(attempt)
		expired := attempt.Err()
		if cancel != nil {
			cancel()
		}
		if err == nil && expired == nil {
			return conn, nil
		}
		if conn != nil {
			conn.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var server *mysql.MySQLError
		if errors.As(err, &server) {
			// ER_CON_COUNT_ERROR and ER_SERVER_SHUTDOWN describe the
			// endpoint, not the credentials or session being established.
			if server.Number == 1040 || server.Number == 1053 {
				continue
			}
			// Preserve the code for errors.Is/As without leaking server-supplied
			// user names, addresses or connection attributes.
			return nil, &mysql.MySQLError{Number: server.Number, SQLState: server.SQLState, Message: "connection rejected"}
		}
		var network net.Error
		if expired != nil || errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, driver.ErrBadConn) || errors.Is(err, mysql.ErrInvalidConn) {
			continue
		}
		return nil, errors.New("database: MySQL connection rejected")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrConnect
}
