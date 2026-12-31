// Package redisjob stores delayed jobs and their execution state in Redis.
// A separate queue.Driver delivers opaque tickets. Reserve a distinct Redis
// prefix and broker destination for each logical subscriber.
package redisjob

import (
	"time"

	"github.com/hyperf/hf/queue/reliable"
)

var (
	// ErrConflict reports an ID or generation conflict.
	ErrConflict = reliable.ErrConflict
	// ErrNotFound reports a missing job.
	ErrNotFound = reliable.ErrNotFound
	// ErrLeaseLost reports that the worker lost its execution lease.
	ErrLeaseLost = reliable.ErrLeaseLost
)

// Config specifies the Redis namespace, delivery driver and execution policy.
type Config = reliable.Config

// Queue manages dispatch, delivery and replay of Redis-backed jobs.
type Queue = reliable.Queue

// Record is a snapshot of one job and its execution state.
type Record = reliable.Record

// Stats counts indexed jobs, including outstanding, due and dead jobs.
type Stats = reliable.Stats

// New borrows cfg.Redis and cfg.Driver. A dispatch-only producer may omit
// both Driver and Handler. The caller owns the clients and their lifetimes.
func New(cfg Config) (*Queue, error) {
	return reliable.New(cfg)
}

// RetryAfter requests a minimum wait before a transient retry. It preserves
// the configured schedule, permanent failures and the attempt limit.
func RetryAfter(err error, delay time.Duration) error {
	return reliable.RetryAfter(err, delay)
}
