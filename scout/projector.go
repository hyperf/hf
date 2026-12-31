// Package scout projects versioned model changes into Elasticsearch.
// Applications submit changes explicitly with [Projector.Apply] or schedule
// them at the SQL commit boundary with [Projector.AfterCommit].
// Use [github.com/hyperf/hf/elasticsearch] for direct index operations.
package scout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/hyperf/hf/data/transaction"
	es "github.com/hyperf/hf/elasticsearch"
)

type Change struct {
	ID      string
	Version int64
	Fields  map[string]any
	Deleted bool
}

// Engine writes Elasticsearch documents and returns one result per document
// in input order. [Projector.Rebuild] and [Projector.Search] require further
// operations supported by [es.Client].
type Engine interface {
	Bulk(context.Context, string, []es.Document) ([]es.Result, error)
}
type Projector struct {
	Engine Engine
	Index  string
}

const tombstone = "hf_deleted"

// Changes for the same ID must advance Version, including deletes and restores.
// A tombstone retains the external version beyond the engine's delete retention.
func prepare(changes []Change) ([]es.Document, error) {
	docs := make([]es.Document, len(changes))
	for i, ch := range changes {
		if ch.ID == "" || len(ch.ID) > 512 || !utf8.ValidString(ch.ID) || ch.Version < 1 {
			return nil, errors.New("scout: invalid id or version")
		}
		fields := map[string]any{tombstone: ch.Deleted}
		if !ch.Deleted {
			for k, v := range ch.Fields {
				if k == tombstone {
					return nil, errors.New("scout: reserved field hf_deleted")
				}
				fields[k] = v
			}
		}
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		docs[i] = es.Document{ID: ch.ID, Version: ch.Version, Source: b}
	}
	return docs, nil
}

type Failed struct{ Items []es.Result }

func (f *Failed) Error() string { return fmt.Sprintf("scout: %d changes failed", len(f.Items)) }
func (f *Failed) Unwrap() error { return es.ErrPartial }

func (p Projector) write(ctx context.Context, docs []es.Document) error {
	if p.Engine == nil || p.Index == "" {
		return errors.New("scout: missing engine or index")
	}
	if len(docs) == 0 {
		return nil
	}
	results, err := p.Engine.Bulk(ctx, p.Index, docs)
	if err != nil && !errors.Is(err, es.ErrPartial) {
		return err
	}
	if len(results) != len(docs) {
		return errors.New("scout: missing bulk results")
	}
	failed := new(Failed)
	for i, r := range results {
		if r.ID != docs[i].ID {
			return errors.New("scout: unexpected bulk result order")
		}
		if !r.OK() && !r.Stale() {
			failed.Items = append(failed.Items, r)
		}
	}
	if len(failed.Items) > 0 {
		return failed
	}
	return nil
}
func (p Projector) Apply(ctx context.Context, changes ...Change) error {
	docs, err := prepare(changes)
	if err != nil {
		return err
	}
	return p.write(ctx, docs)
}

// AfterCommit snapshots fields now. A failed post-commit hook does not roll back SQL.
func (p Projector) AfterCommit(s *transaction.Scope, changes ...Change) error {
	if p.Engine == nil || p.Index == "" || s == nil {
		return errors.New("scout: missing engine, index or transaction")
	}
	docs, err := prepare(changes)
	if err != nil {
		return err
	}
	s.AfterCommit(func(ctx context.Context) error { return p.write(ctx, docs) })
	return nil
}

// Rebuild creates a fresh physical index from a bounded, quiescent snapshot.
// Include tombstones to reject stale deliveries. No automatic cleanup on failure:
// inspect alias state first, since acknowledgement of a cutover may have been lost.
func (p Projector) Rebuild(ctx context.Context, old, next string, mapping json.RawMessage, changes []Change) error {
	e, ok := p.Engine.(interface {
		Create(context.Context, string, json.RawMessage) error
		Refresh(context.Context, string) error
		SwapAlias(context.Context, string, string, string) error
	})
	if !ok {
		return errors.New("scout: engine does not support alias rebuild")
	}
	if p.Index == "" || next == p.Index || next == old || old == p.Index {
		return errors.New("scout: expected distinct physical indices and alias")
	}
	docs, err := prepare(changes)
	if err != nil {
		return err
	}
	if err = e.Create(ctx, next, mapping); err != nil {
		return err
	}
	replacement := Projector{p.Engine, next}
	if err = replacement.write(ctx, docs); err != nil {
		return err
	}
	if err = e.Refresh(ctx, next); err != nil {
		return err
	}
	return e.SwapAlias(ctx, p.Index, old, next)
}

// Search excludes logical deletes. query must be an Elasticsearch query clause.
func (p Projector) Search(ctx context.Context, query json.RawMessage, size int) ([]es.Hit, error) {
	e, ok := p.Engine.(interface {
		Search(context.Context, string, json.RawMessage, int) ([]es.Hit, error)
	})
	if !ok {
		return nil, errors.New("scout: engine does not support search")
	}
	clause, err := json.Marshal(map[string]any{"bool": map[string]any{"must": query, "filter": map[string]any{"term": map[string]bool{tombstone: false}}}})
	if err != nil {
		return nil, err
	}
	return e.Search(ctx, p.Index, clause, size)
}
