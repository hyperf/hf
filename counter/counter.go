// Package counter provides process-local and Redis-backed counters.
// Its types are shared with [github.com/hyperf/hf/memory].
package counter

import (
	"github.com/hyperf/hf/memory"
	"github.com/redis/go-redis/v9"
)

// Counter supports atomic increments and reads.
type Counter = memory.Counter

// Local is an in-process counter. Its zero value is ready for use.
type Local = memory.Local

// Shared uses a Redis key. A missing key reads as zero.
type Shared = memory.Shared

// NewShared borrows client. The application owns the key's lifetime.
// Reconcile an ambiguous increment before retrying it.
func NewShared(client redis.Cmdable, key string) (*Shared, error) {
	return memory.NewShared(client, key)
}
