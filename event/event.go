// Package event dispatches synchronous events. Dispatcher uses exact names;
// NamedDispatcher also supports explicit name matching rules.
package event

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Listener receives the caller's context and payload. Returning an error
// immediately aborts dispatch and passes that error back to the caller.
type Listener func(context.Context, any) error

// Stoppable payloads can end propagation after any successful listener.
type Stoppable interface {
	IsPropagationStopped() bool
}

type registration struct {
	priority int
	listener Listener
}

type queue struct {
	entries []registration
	frozen  bool
}

// Dispatcher is safe for concurrent use. Its zero value is ready to use.
// Listeners and their payloads must handle any concurrent access themselves.
type Dispatcher struct {
	mu      sync.Mutex
	queues  map[string]*queue
	binding bool
}

// New returns an empty dispatcher.
func New() *Dispatcher { return &Dispatcher{} }

// queueFor must be called with d.mu held.
func (d *Dispatcher) queueFor(name string) *queue {
	if d.queues == nil {
		d.queues = make(map[string]*queue)
	}
	if d.queues[name] == nil {
		d.queues[name] = &queue{}
	}
	return d.queues[name]
}

// On registers a listener. Higher priorities run first, ties in registration
// order. As with Hyperf's cache for named classes, registering after the first
// Dispatch for this name succeeds but does not change that name's queue.
func (d *Dispatcher) On(name string, priority int, listener Listener) error {
	return d.on([]string{name}, priority, listener)
}

// names starts with the registered name, followed by its concrete matches.
func (d *Dispatcher) on(names []string, priority int, listener Listener) error {
	if names[0] == "" {
		return errors.New("event: empty name")
	}
	if listener == nil {
		return errors.New("event: nil listener")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.binding {
		// A bus supplied by the caller may already have immutable snapshots.
		// Validate every target before changing any of the matching queues.
		for _, name := range names {
			if q := d.queues[name]; q != nil && q.frozen {
				return fmt.Errorf("event: cannot bind %q: %q was already dispatched", names[0], name)
			}
		}
	}
	for _, name := range names {
		q := d.queueFor(name)
		if !q.frozen {
			q.entries = append(q.entries, registration{priority, listener})
		}
	}
	return nil
}

func (d *Dispatcher) snapshot(name string) ([]registration, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.binding {
		return nil, fmt.Errorf("event: cannot dispatch %q before listener binding completes", name)
	}
	q := d.queueFor(name)
	if !q.frozen {
		slices.SortStableFunc(q.entries, func(a, b registration) int {
			return cmp.Compare(b.priority, a.priority)
		})
		q.frozen = true
	}
	return q.entries, nil
}

// Dispatch calls each listener synchronously without holding the registry lock.
// The stop check deliberately follows the callback, even for a pre-stopped event.
func (d *Dispatcher) Dispatch(ctx context.Context, name string, payload any) error {
	if name == "" {
		return errors.New("event: empty name")
	}
	entries, err := d.snapshot(name)
	if err != nil {
		return err
	}
	return dispatch(ctx, entries, payload)
}

// DispatchLazy freezes the same listener snapshot as Dispatch, then creates
// one shared payload only if needed. build runs synchronously without a lock.
func (d *Dispatcher) DispatchLazy(ctx context.Context, name string, build func() any) error {
	if name == "" || build == nil {
		return errors.New("event: expected name and payload builder")
	}
	entries, err := d.snapshot(name)
	if err != nil || len(entries) == 0 {
		return err
	}
	return dispatch(ctx, entries, build())
}

func dispatch(ctx context.Context, entries []registration, payload any) error {
	stop, _ := payload.(Stoppable)
	for _, entry := range entries {
		if err := entry.listener(ctx, payload); err != nil {
			return err
		}
		if stop != nil && stop.IsPropagationStopped() {
			break
		}
	}
	return nil
}
