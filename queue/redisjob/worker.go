package redisjob

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/hyperf/hf/internal/errutil"
	"github.com/hyperf/hf/queue"
)

var errProducer = errors.New("redisjob: producer has no driver")

func retryDelay(delays []int64, attempt int) int64 {
	return delays[min(attempt, len(delays))-1]
}

func one(ctx context.Context, fn queue.Handler, m queue.Message) (reason string, delayMS int64) {
	defer func() {
		if recover() != nil {
			reason = "panic"
		}
	}()
	var timedOut bool
	err := queue.RunAttempt(ctx, m, func(call context.Context, msg queue.Message) error {
		err := fn(call, msg)
		// Closing a slow resource may consume the rest of the deadline.
		timedOut = call.Err() == context.DeadlineExceeded
		return err
	})
	switch {
	case err == nil:
		return "done", 0
	case queue.IsPermanent(err):
		return "permanent", 0
	case timedOut || errors.Is(err, context.DeadlineExceeded):
		return "timeout", 0
	default:
		var hint *deferredRetry
		if errors.As(err, &hint) {
			delayMS = int64((hint.wait-1)/time.Millisecond) + 1
		}
		return "retry", delayMS
	}
}

// Handle consumes a broker ticket. A nil return authorizes an acknowledgment
// only after the state transition, or for already superseded tickets. A
// cancelled or abandoned attempt is recoverable when its lease expires.
func (q *Queue) Handle(ctx context.Context, ticket queue.Message) error {
	if q.cfg.Handler == nil {
		return errProducer
	}
	var token string
	if ticket.Validate() != nil || ticket.Name != q.ticketName || json.Unmarshal(ticket.Payload, &token) != nil || token == "" {
		return queue.ErrInvalid
	}
	// Charge Redis round-trip time to the ownership budget. An old response
	// must never start a callback after a peer can reclaim its lease.
	cutoff := time.Now().Add(q.cfg.Lease)
	r, err := q.change(ctx, "begin", ticket.ID, token, ticket.Generation, q.cfg.Lease.Milliseconds())
	if err != nil {
		return err
	}
	if r[0] == "skip" {
		return nil
	}
	if len(r) != 4 || r[0] != "work" {
		return errState
	}
	m, err := queue.Decode([]byte(r[1]))
	n, e := strconv.Atoi(r[2])
	var delays []int64
	if err != nil || m.ID != ticket.ID || m.Generation != 0 || e != nil || n < 1 || json.Unmarshal([]byte(r[3]), &delays) != nil || len(delays) == 0 {
		return errState
	}
	m.Generation = ticket.Generation
	if end := time.Now().Add(q.cfg.Timeout); end.Before(cutoff) {
		cutoff = end
	}
	attempt, cancel := context.WithDeadline(ctx, cutoff)
	defer cancel()
	if err := attempt.Err(); err != nil {
		return err
	}
	// Join the callback even on cancellation. runtime.Goexit unwinds its
	// goroutine without returning to the caller, so handle it like a panic.
	done := make(chan struct{})
	reason, delayMS := "goexit", int64(0)
	go func() {
		defer close(done)
		reason, delayMS = one(attempt, q.cfg.Handler, m)
	}()
	<-done
	delayMS = max(delayMS, retryDelay(delays, n))
	_, err = q.change(ctx, "finish", ticket.ID, token, reason, delayMS, q.cfg.Retention.Milliseconds())
	return err
}

// Consume borrows the driver. It does not publish due jobs.
func (q *Queue) Consume(ctx context.Context) error {
	if q.cfg.Driver == nil {
		return errProducer
	}
	return q.cfg.Driver.Consume(ctx, q.Handle)
}

// Run pumps due jobs and consumes tickets until either side fails. It waits
// for both to exit before returning; the caller can then close the driver.
func (q *Queue) Run(ctx context.Context, interval time.Duration, limit int) error {
	if interval <= 0 || limit < 1 || limit > 1000 {
		return errors.New("redisjob: invalid interval or batch")
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 2)
	start := func(f func() error) {
		go func() {
			err := errors.New("redisjob: driver exited without returning")
			defer func() {
				if recover() != nil {
					err = errors.New("redisjob: driver panic")
				}
				result <- err
			}()
			err = f()
		}()
	}
	start(func() error { return q.Consume(run) })
	start(func() error {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if _, err := q.Pump(run, limit); err != nil {
				return err
			}
			select {
			case <-run.Done():
				return run.Err()
			case <-ticker.C:
			}
		}
	})
	first := <-result
	cancel()
	second := <-result
	// A driver can return cancellation joined with a cleanup failure.
	if second != nil && !errutil.Only(second, context.Canceled) {
		return errors.Join(first, second)
	}
	if errutil.Only(first, context.Canceled) {
		return context.Canceled
	}
	return first
}
