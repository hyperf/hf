package redisjob

import "time"

// WithHyperfRetries returns a copy using Hyperf's failure retry count, not
// the total execution count. One delay is a constant; an empty list follows
// RedisDriver's empty-array fallback of ten seconds. New validates the result.
func (c Config) WithHyperfRetries(maxRetries int, delays ...time.Duration) Config {
	c.Attempts = 0
	if maxRetries >= 0 && maxRetries < 10000 {
		c.Attempts = maxRetries + 1
	}
	c.Backoff = 10 * time.Second
	c.RetryDelays = append([]time.Duration(nil), delays...)
	return c
}

type deferredRetry struct {
	cause error
	wait  time.Duration
}

func (e *deferredRetry) Error() string { return e.cause.Error() }
func (e *deferredRetry) Unwrap() error { return e.cause }

// WithQueueCause keeps an explicit parent delay when queue.RunAttempt
// separates a child Worker's business error from its diagnostics.
func (e *deferredRetry) WithQueueCause(err error) error {
	return RetryAfter(err, e.wait)
}

// RetryAfter requests a minimum wait before the next transient retry.
// It cannot shorten the configured schedule or bypass a permanent failure
// or the attempt limit. Nonpositive delays and nil errors pass through.
func RetryAfter(err error, delay time.Duration) error {
	if err == nil || delay <= 0 {
		return err
	}
	return &deferredRetry{cause: err, wait: delay}
}
