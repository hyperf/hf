package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/hyperf/hf/starter/tasks"
)

// ttl uses two IDs, so both same-value and changed-value reuse can be tried
// immediately after each natural expiration. It does not resume across gaps.
func (p *probe) ttl(ctx context.Context, preview bool) error {
	if err := p.claim(ctx); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.jobs.Work(work); cancel() }()
	err := p.cycles(work, preview)
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		err = errors.Join(err, e)
	}
	return err
}

func (p *probe) cycles(ctx context.Context, preview bool) error {
	start := time.Now()
	enc := json.NewEncoder(os.Stdout)
	previous := map[string]int64{}
	for round := 1; round <= 3; round++ {
		var rows []observation
		for _, id := range []string{"same", "changed"} {
			value := "tea"
			if id == "changed" && round == 2 {
				value = "mint"
			}
			row, err := p.submit(ctx, id, value)
			if err != nil {
				return err
			}
			if err = enc.Encode(map[string]any{"round": round, "event": "insert", "exclusive": exclusive, "observation": row}); err != nil {
				return err
			}
			rows = append(rows, row)
		}
		// Third insertion confirms post-expiry reuse after the second window.
		if round == 3 {
			return nil
		}
		phase := map[string]string{}
		for {
			expired := 0
			for _, row := range rows {
				now, err := p.read(ctx, row.ID)
				if err != nil {
					return err
				}
				if prev := previous[row.ID]; prev != 0 && (now.Seen < prev || now.Seen-prev > 15000) {
					return errors.New("TTL observation gap or clock reversal")
				}
				previous[row.ID] = now.Seen
				if err = row.compare(now); err != nil {
					return err
				}
				stage := "both"
				if now.JobEnd == -2 {
					stage = "result-only"
				}
				if now.ResultEnd == -2 {
					stage = "expired"
					expired++
				}
				if stage != phase[row.ID] {
					if stage == "expired" {
						if phase[row.ID] != "result-only" {
							return errors.New("missed result-only window")
						}
						if _, err = p.jobs.Result(ctx, row.ID); !errors.Is(err, tasks.ErrNotFound) {
							return fmt.Errorf("result still visible: %s", row.ID)
						}
					} else {
						if err = p.jobs.Publish(ctx, row.ID, row.Value); err != nil {
							return err
						}
						if err = p.jobs.Publish(ctx, row.ID, row.Value+"-conflict"); !errors.Is(err, tasks.ErrConflict) {
							return fmt.Errorf("unexpected reuse: %s", row.ID)
						}
						after, e := p.read(ctx, row.ID)
						if e != nil {
							return e
						}
						if e = row.compare(after); e != nil {
							return e
						}
					}
					phase[row.ID] = stage
				}
				if err = enc.Encode(map[string]any{"round": round, "event": stage, "observation": now}); err != nil {
					return err
				}
			}
			// End only the short observation. Leave both records untouched.
			if preview && time.Since(start) >= 30*time.Minute {
				return nil
			}
			if expired == len(rows) {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
			}
		}
	}
	return nil
}
