package counter_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/hyperf/hf/counter"
	"github.com/hyperf/hf/memory"
	"github.com/redis/go-redis/v9"
)

func TestMixedCounters(t *testing.T) {
	// Registries keyed by the interface type must still find old providers.
	if reflect.TypeFor[counter.Counter]() != reflect.TypeFor[memory.Counter]() {
		t.Fatal("counter interface identity changed")
	}
	var old *memory.Local = new(counter.Local)
	if _, err := old.Add(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	var current counter.Counter = old
	if n, err := current.Load(t.Context()); err != nil || n != 7 {
		t.Fatal(n, err)
	}
}

type capture struct {
	redis.Cmdable
	key string
}

func (c *capture) IncrBy(_ context.Context, key string, n int64) *redis.IntCmd {
	c.key = key
	return redis.NewIntResult(n, nil)
}

func TestSharedBorrowsClient(t *testing.T) {
	client := new(capture)
	c, err := counter.NewShared(client, "inventory")
	if err != nil {
		t.Fatal(err)
	}
	var old *memory.Shared = c
	if n, err := old.Add(t.Context(), -3); err != nil || client.key != "inventory" || n != -3 {
		t.Fatal(client.key, n, err)
	}
	if _, err := counter.NewShared(client, ""); err == nil {
		t.Fatal("accepted empty key")
	}
}
