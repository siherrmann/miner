package miner

import (
	"context"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// CreateEntity stores the entities the extractor sig found and makes it the
// extractor of the workspace; the next Index weaves them into the graph. It
// returns how many atoms were stored.
func (m *Miner) CreateEntity(ctx context.Context, sig string, entities []model.Entity) (int, error) {
	if err := model.Validate(&model.EntityFilter{Sig: sig}, model.TagList); err != nil {
		return 0, err
	}
	items := make([]feed.AtomEntities, len(entities))
	for i := range entities {
		if err := model.Validate(&entities[i], model.TagCreate); err != nil {
			return 0, err
		}
		items[i] = feed.AtomEntities{Hash: entities[i].Hash, Spans: spansOf(entities[i].Spans)}
	}
	n := 0
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		n, err = feed.CreateEntity(ctx, ws, sig, items)
		return err
	})
	return n, err
}

// UpdateEntity names the extractor whose entities the graph build uses from
// now on ("" = grammar entities only).
func (m *Miner) UpdateEntity(ctx context.Context, sig string) error {
	return m.feed(ctx, func(ws *knowledge.Workspace) error { return feed.UpdateEntity(ctx, ws, sig) })
}

// GetEntity is the signature of the extractor whose entities the graph build
// uses, "" for the entities of the grammars alone.
func (m *Miner) GetEntity(ctx context.Context) (string, error) {
	sig := ""
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		sig, err = feed.GetEntity(ctx, ws)
		return err
	})
	return sig, err
}

// ListEntity lists the atoms the extractor filter.Sig has not read yet, with
// the text it reads.
func (m *Miner) ListEntity(ctx context.Context, filter model.EntityFilter) ([]model.Atom, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	var out []model.Atom
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.ListEntity(ctx, ws, filter)
		return err
	})
	return out, err
}

// spansOf converts the spans of the API to those of the feed.
func spansOf(spans []model.Span) []feed.Span {
	if spans == nil {
		return nil
	}
	out := make([]feed.Span, len(spans))
	for i, s := range spans {
		out[i] = feed.Span(s)
	}
	return out
}
