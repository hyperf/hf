package queue

import (
	"context"
	"errors"
	"hash/fnv"
)

// Partitions serializes synchronous deliveries per partition in one process.
// Assign each index its own driver, broker destination and Redis job queue
// prefix. Use the same key and partition count across restarts. This is not
// distributed exclusion or a substitute for transactional receipts.
type Partitions struct{ gates []chan struct{} }

// NewPartitions creates 1 to 65536 independently cancellable admission gates.
func NewPartitions(count int) (*Partitions, error) {
	if count < 1 || count > 65536 {
		return nil, errors.New("queue: invalid partition count")
	}
	p := &Partitions{gates: make([]chan struct{}, count)}
	for i := range p.gates {
		p.gates[i] = make(chan struct{}, 1)
	}
	return p, nil
}

// Do waits for the partition selected by FNV-1a-32(key) modulo count and
// calls fn at most once. Keep the gate through acknowledgment. The caller
// must propagate ctx to fn's I/O and must not re-enter the same partition.
func (p *Partitions) Do(ctx context.Context, key string, fn func(index int) error) error {
	if p == nil || len(p.gates) == 0 || !validKey(key) || fn == nil {
		return ErrInvalid
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key))
	index := int(hash.Sum32() % uint32(len(p.gates)))
	gate := p.gates[index]
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(index)
}
