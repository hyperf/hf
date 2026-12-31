package checkout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	orderqueue "github.com/hyperf/hf/async"
	"github.com/redis/go-redis/v9"
)

// OrderQueue borrows the application's existing clients. Only their providers
// own and close them, including when a one-shot command returns an error.
//
//hyperf:provide
func OrderQueue(db *sql.DB, cache *redis.Client) *orderqueue.Queue {
	return &orderqueue.Queue{DB: db, R: cache}
}

func validEventID(id string) bool {
	parts := strings.SplitN(id, ":", 3)
	if len(parts) != 3 || parts[0] != "order" {
		return false
	}
	// Match orderqueue.Decode: canonical unsigned BIGINT order and positive SQL INT version.
	order, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || order == 0 || strconv.FormatUint(order, 10) != parts[1] {
		return false
	}
	version, err := strconv.ParseUint(parts[2], 10, 31)
	return err == nil && version > 0 && strconv.FormatUint(version, 10) == parts[2]
}

func queueResult(id, status string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(struct {
		ID     string `json:"event_id,omitempty"`
		Status string `json:"status"`
	}{id, status})
	return string(b), err
}

// Relay publishes one outbox event without forcing redelivery on retries.
//
//hyperf:command relay
func Relay(ctx context.Context, args []string, q *orderqueue.Queue) (string, error) {
	if len(args) != 1 || !validEventID(args[0]) {
		return "", errors.New("usage: shop relay order:<id>:<version>")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := q.Relay(ctx, args[0], false, func(string) {})
	return queueResult(args[0], status, err)
}

// Consume takes at most one available delivery, independent of the last relay.
// The queue applies the inbox transaction before acknowledging the delivery.
//
//hyperf:command consume
func Consume(ctx context.Context, args []string, q *orderqueue.Queue) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: shop consume")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := q.Consume(ctx, false, func(string) {})
	return queueResult("", status, err)
}
