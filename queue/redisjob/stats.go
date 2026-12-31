package redisjob

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// Stats counts indexed jobs, never payloads or driver tickets.
type Stats struct {
	Outstanding int64 `json:"outstanding"` // Scheduled, awaiting receipt or running.
	Due         int64 `json:"due"`         // Subset eligible for Pump, including expired leases.
	Dead        int64 `json:"dead"`        // Parked until replay.
}

var counts = redis.NewScript(`
local clock = redis.call('TIME')
local now = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000)
return {redis.call('ZCARD', KEYS[1]), redis.call('ZCOUNT', KEYS[1], '-inf', now),
        redis.call('ZCARD', KEYS[2])}`)

// Stats returns a single Redis-time snapshot without scanning job bodies.
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	if err := ctx.Err(); err != nil {
		return Stats{}, err
	}
	n, err := counts.Run(ctx, q.cfg.Redis, []string{q.due, q.dead}).Int64Slice()
	if err != nil {
		return Stats{}, err
	}
	if len(n) != 3 {
		return Stats{}, errState
	}
	return Stats{Outstanding: n[0], Due: n[1], Dead: n[2]}, nil
}
