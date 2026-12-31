// Package memory makes the scope of counters explicit. A Local has one
// process's lifetime. Shared delegates atomic increments to a Redis server.
// New callers can use [github.com/hyperf/hf/counter] with the same types.
package memory

import (
	"context"
	"errors"
	"github.com/redis/go-redis/v9"
	"sync/atomic"
)

type Counter interface {
	Add(context.Context, int64) (int64, error)
	Load(context.Context) (int64, error)
}
type Local struct{ value atomic.Int64 }

func (c *Local) Add(ctx context.Context, n int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return c.value.Add(n), nil
}
func (c *Local) Load(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return c.value.Load(), nil
}

type Shared struct {
	client redis.Cmdable
	key    string
}

// NewShared borrows the client. Keys persist until explicitly retired by the
// application. Do not retry an ambiguous increment as if it had failed.
func NewShared(client redis.Cmdable, key string) (*Shared, error) {
	if client == nil || key == "" {
		return nil, errors.New("memory: missing client or key")
	}
	return &Shared{client, key}, nil
}
func (c *Shared) Add(ctx context.Context, n int64) (int64, error) {
	return c.client.IncrBy(ctx, c.key, n).Result()
}
func (c *Shared) Load(ctx context.Context) (int64, error) {
	v, err := c.client.Get(ctx, c.key).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return v, err
}
