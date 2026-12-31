package data

import (
	"context"
	"database/sql"
	"errors"
	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"os"
	"time"
)

// Open connects to the local order fixture on one of its two test ports.
// It ignores application connection settings.
func Open() (*sql.DB, func() error, error) {
	port := os.Getenv("M3_DB_PORT")
	if port == "" {
		port = "13306"
	}
	if port != "13306" && port != "14000" {
		return nil, nil, errors.New("only local test ports allowed")
	}
	db, e := sql.Open("mysql", "m3:m3test@tcp(127.0.0.1:"+port+")/m3test?parseTime=true&loc=UTC&timeout=3s&readTimeout=10s&writeTimeout=3s")
	if e != nil {
		return nil, nil, e
	}
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	c, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if e = db.PingContext(c); e != nil {
		db.Close()
		return nil, nil, e
	}
	return db, db.Close, nil
}

// Cache connects to the order fixture's local Redis instance.
func Cache() (*redis.Client, func() error, error) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:16379", DB: 0, Protocol: 2, MaxRetries: -1, ContextTimeoutEnabled: true})
	c, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if e := client.Ping(c).Err(); e != nil {
		client.Close()
		return nil, nil, e
	}
	return client, client.Close, nil
}
func CacheKey(tenant, id string) string { return "m3:order:" + tenant + ":" + id }
