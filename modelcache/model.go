// Package modelcache caches explicitly projected models using the Redis store.
package modelcache

import (
	"context"
	"errors"
	"time"

	"github.com/hyperf/hf/cache"
	"github.com/hyperf/hf/codec/json"
	"github.com/hyperf/hf/database"
	"github.com/hyperf/hf/orm"
)

// Model requires a lossless JSON representation for fields used by readers.
// Use distinct namespaces for different tenants, projections and visibility.
type Model[T any, K comparable] struct {
	store    *cache.Store
	outbox   *Invalidations
	ttl      time.Duration
	identify func(T) K
	key      func(K) string
}

var ErrIdentity = errors.New("modelcache: unexpected model identity")

func New[T any, K comparable](store *cache.Store, ttl time.Duration, identify func(T) K, key func(K) string) (*Model[T, K], error) {
	if store == nil || ttl < time.Millisecond || identify == nil || key == nil {
		return nil, errors.New("modelcache: missing mapping, store or TTL")
	}
	return &Model[T, K]{store: store, ttl: ttl, identify: identify, key: key}, nil
}

// WithInvalidations returns a copy that checks the primary outbox before
// accessing Redis. Every mutation must enqueue the same key in its transaction,
// and q must delete from this store. The original model remains unchanged.
func (m *Model[T, K]) WithInvalidations(q *Invalidations) (*Model[T, K], error) {
	if q == nil || q.writer == nil {
		return nil, errors.New("modelcache: missing invalidation outbox")
	}
	guarded := *m
	guarded.outbox = q
	return &guarded, nil
}

// Find fills only from the writer. A lagging replica must never republish a
// value after an invalidation. Transactions, sticky and GTID-positioned reads bypass Redis entirely.
// The loader executes only on a miss or a bypass, not on cache hits.
func (m *Model[T, K]) Find(ctx context.Context, s *database.Session, id K, load func(context.Context, database.Executor, K) (T, error)) (T, error) {
	var zero T
	if s == nil || load == nil {
		return zero, errors.New("modelcache: missing session or loader")
	}
	read := func(c context.Context, executor database.Executor) (T, error) {
		v, err := load(c, executor, id)
		if err != nil {
			return zero, err
		}
		if m.identify(v) != id {
			return zero, ErrIdentity
		}
		return v, nil
	}
	if s.BypassCache() {
		return read(ctx, s.Reader())
	}
	key := m.key(id)
	if q := m.outbox; q != nil {
		if s.Primary() != q.writer {
			return zero, errors.New("modelcache: outbox and session must share a writer")
		}
		// Check before the cache lookup. An acknowledgment can disappear only
		// after deletion, which also revokes the lease of any earlier fill.
		pending, err := q.hasPending(ctx, key)
		if err != nil {
			return zero, err
		}
		if pending {
			return read(ctx, s.Primary())
		}
	}
	raw, err := m.store.Remember(ctx, key, m.ttl, func(c context.Context) ([]byte, error) {
		v, err := read(c, s.Primary())
		if err != nil {
			return nil, err
		}
		return json.Encode(v)
	})
	if err != nil {
		return zero, err
	}
	v, err := json.Decode[*T](raw)
	if err != nil {
		return zero, err
	}
	if v == nil || m.identify(*v) != id {
		return zero, ErrIdentity
	}
	return *v, nil
}

func (m *Model[T, K]) Forget(ctx context.Context, id K) error {
	return m.store.Delete(ctx, m.key(id))
}

// AfterCommit is an orm.Options callback. Do not call it before commit.
func (m *Model[T, K]) AfterCommit(ctx context.Context, _ orm.Event, v T) error {
	return m.Forget(ctx, m.identify(v))
}
