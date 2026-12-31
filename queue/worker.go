package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/hyperf/hf/internal/jobwire"
	"github.com/hyperf/hf/invocation"
)

// Registry is safe for concurrent access. Registration never overwrites a job.
type Registry struct {
	mu   sync.RWMutex
	jobs map[string]Handler
}

func (r *Registry) Handle(name string, fn Handler) error {
	if jobwire.Name(name) != name {
		return errors.New("queue: hf.trace.v1. is reserved for traced jobs")
	}
	if r == nil || !validKey(name) || fn == nil {
		return errors.New("queue: require registry, name and handler")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jobs == nil {
		r.jobs = make(map[string]Handler)
	}
	if _, ok := r.jobs[name]; ok {
		return fmt.Errorf("queue: duplicate job %q", name)
	}
	r.jobs[name] = fn
	return nil
}

// Register decodes the payload afresh on every attempt. The ID is stable across retries.
// A traced envelope must pass through telemetry.JobHandler first.
func Register[T any](r *Registry, name string, fn func(context.Context, string, T) error) error {
	if fn == nil {
		return errors.New("queue: nil typed handler")
	}
	return r.Handle(name, func(ctx context.Context, m Message) error {
		if _, body := jobwire.Split(m.Payload); jobwire.Name(m.Name) != m.Name || body != nil {
			return Permanent(errors.New("queue: traced job requires telemetry.JobHandler before typed decoding"))
		}
		var input T
		if err := json.Unmarshal(m.Payload, &input); err != nil {
			return Permanent(err)
		}
		return fn(ctx, m.ID, input)
	})
}

var ErrPermanent = errors.New("queue: permanent failure")

// deliveryError retains all errors for diagnostics while recording the
// dispatch decision separately from cleanup and dead-letter sink failures.
type deliveryError struct {
	error
	cause error
}

func (e *deliveryError) Unwrap() error { return e.error }

func Permanent(err error) error { return errors.Join(ErrPermanent, err) }

// IsPermanent reports whether the handler requested a terminal failure.
// Use it for delivery decisions. errors.Is also sees scope cleanup errors.
func IsPermanent(err error) bool {
	return errors.Is(businessCause(err), ErrPermanent)
}

// A handler may return the result of an independent child Worker. Ignore
// its diagnostics, preserving decisions on sibling branches in either order.
// Errors without Worker diagnostics pass through unchanged.
func businessCause(err error) error {
	var diagnostic *deliveryError
	if !errors.As(err, &diagnostic) {
		return err
	}
	for node := err; node != nil; node = errors.Unwrap(node) {
		switch e := node.(type) {
		case *deliveryError:
			return businessCause(e.cause)
		case interface { // Preserve an explicit redisjob.RetryAfter around a child failure.
			Unwrap() error
			WithQueueCause(error) error
		}:
			cause := businessCause(e.Unwrap())
			if wrapped := e.WithQueueCause(cause); wrapped != nil {
				return wrapped
			}
			// A third-party wrapper must never convert a failed job to success.
			return cause
		case interface{ Unwrap() []error }:
			var causes []error
			for _, child := range e.Unwrap() {
				causes = append(causes, businessCause(child))
			}
			return errors.Join(causes...)
		}
	}
	return err
}

type Failure struct {
	Message  Message
	Attempts int
	Cause    error
}
type Policy struct {
	Attempts int           // Total attempts per delivery. Zero selects one.
	Timeout  time.Duration // Per attempt, cooperative.
	Backoff  time.Duration // Fixed interval; zero means retry immediately.
	// Returning nil confirms durable storage of a terminal failure.
	// With no sink the driver leaves the message unacknowledged.
	DeadLetter func(context.Context, Failure) error
}

type Worker struct {
	registry *Registry
	policy   Policy
}

func NewWorker(r *Registry, p Policy) (*Worker, error) {
	if r == nil || p.Attempts < 0 || p.Timeout < 0 || p.Backoff < 0 {
		return nil, errors.New("queue: invalid worker policy")
	}
	if p.Attempts == 0 {
		p.Attempts = 1
	}
	return &Worker{r, p}, nil
}

type attemptKey struct{}
type delivery struct {
	id, name   string
	generation uint64
}

// RunAttempt runs h in a fresh job scope for a scheduler that owns the
// deadline, retries and dead letters. Pass the supplied context through
// middleware. A Worker handling this delivery dispatches just once in that
// scope. Cleanup is logged separately. Panics propagate after cleanup.
func RunAttempt(ctx context.Context, m Message, h Handler) error {
	if ctx == nil || h == nil {
		return errors.New("queue: context and handler required")
	}
	ctx = context.WithValue(ctx, attemptKey{}, delivery{m.ID, jobwire.Name(m.Name), m.Generation})
	err, _ := invoke(ctx, m, h)
	if cause := businessCause(err); cause != nil {
		return cause
	}
	return err
}

func invoke(ctx context.Context, m Message, h Handler) (err, cleanup error) {
	ctx, scope := invocation.Begin(ctx, invocation.Job, jobwire.Name(m.Name))
	defer func() {
		cleanup = scope.Close()
		if cleanup != nil {
			log.Print("queue: job scope cleanup failed")
		}
	}()
	return h(ctx, m), nil
}

func (w *Worker) Handle(ctx context.Context, m Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	w.registry.mu.RLock()
	h := w.registry.jobs[jobwire.Name(m.Name)]
	w.registry.mu.RUnlock()
	f := Failure{Message: m}
	if h == nil {
		f.Cause = Permanent(fmt.Errorf("unknown job %q", m.Name))
	}
	if owner, ok := ctx.Value(attemptKey{}).(delivery); ok {
		// A job dispatched by this handler, even with the same ID, is a
		// separate delivery. Do not pass the scheduler's marker to it.
		ctx = context.WithValue(ctx, attemptKey{}, nil)
		if owner == (delivery{m.ID, jobwire.Name(m.Name), m.Generation}) {
			if h == nil {
				return f.Cause
			}
			m.Payload = bytes.Clone(m.Payload)
			return h(ctx, m)
		}
	}
	var permanent bool
	dispatch := func(ctx context.Context, m Message) (err error) {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("queue: handler panic: %v", v)
			}
		}()
		m.Payload = bytes.Clone(m.Payload)
		err = h(ctx, m)
		permanent = IsPermanent(err)
		return err
	}
	var cleanup error
	for h != nil && f.Attempts < w.policy.Attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		f.Attempts++
		attempt := ctx
		var cancel context.CancelFunc
		if w.policy.Timeout > 0 {
			attempt, cancel = context.WithTimeout(ctx, w.policy.Timeout)
		}
		f.Cause, cleanup = invoke(attempt, m, dispatch)
		if cancel != nil {
			cancel()
		}
		// An explicit successful return wins over a deadline racing with a commit.
		if f.Cause == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if permanent || f.Attempts == w.policy.Attempts {
			break
		}
		if w.policy.Backoff > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(w.policy.Backoff):
			}
		}
	}
	if w.policy.DeadLetter != nil {
		if err := w.park(ctx, f); err != nil {
			// Failed storage must leave the delivery recoverable.
			return &deliveryError{errors.Join(f.Cause, cleanup, fmt.Errorf("dead letter: %w", err)), errors.New("queue: dead letter failed")}
		}
		return nil
	}
	if cleanup != nil {
		return &deliveryError{errors.Join(f.Cause, cleanup), f.Cause}
	}
	return f.Cause
}

func (w *Worker) park(ctx context.Context, f Failure) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("queue: dead letter panic: %v", v)
		}
	}()
	return w.policy.DeadLetter(ctx, f)
}

// Run borrows a driver. Its owner closes it after all operations return.
func (w *Worker) Run(ctx context.Context, d Driver) error {
	if d == nil {
		return errors.New("queue: nil driver")
	}
	return d.Consume(ctx, w.Handle)
}
