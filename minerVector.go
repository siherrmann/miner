package miner

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// CreateVector stores the vectors of the embedder sig. The first vectors name
// the signature and the dimension of the workspace; later ones must match
// them (feed.ErrSigChanged). It returns how many were stored.
func (m *Miner) CreateVector(ctx context.Context, sig string, vectors []model.Vector) (int, error) {
	if err := model.Validate(&model.VectorFilter{Sig: sig}, model.TagList); err != nil {
		return 0, err
	}
	b := feed.VectorBatch{Sig: sig, Hashes: make([]string, len(vectors)), Vecs: make([][]float32, len(vectors))}
	for i := range vectors {
		if err := model.Validate(&vectors[i], model.TagCreate); err != nil {
			return 0, err
		}
		b.Hashes[i], b.Vecs[i] = vectors[i].Hash, vectors[i].Values
	}
	n := 0
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		n, err = feed.CreateVector(ctx, ws, b)
		return err
	})
	return n, err
}

// DeleteVector drops the stored vectors whose hash is not in filter.Keep; a
// nil Keep drops every vector and the signature. It returns how many went.
func (m *Miner) DeleteVector(ctx context.Context, filter model.VectorFilter) (int, error) {
	if err := model.Validate(&filter, model.TagDelete); err != nil {
		return 0, err
	}
	var keep map[string]bool
	if filter.Keep != nil {
		keep = make(map[string]bool, len(filter.Keep))
		for _, h := range filter.Keep {
			keep[h] = true
		}
	}
	n := 0
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		n, err = feed.DeleteVector(ctx, ws, keep)
		return err
	})
	return n, err
}

// GetVector describes the stored vectors: the signature of the embedder, the
// dimension and the fingerprint. No vector stored is model.ErrNotFound.
func (m *Miner) GetVector(ctx context.Context) (*model.VectorInfo, error) {
	var out *model.VectorInfo
	err := m.workspace(ctx, func(ws *knowledge.Workspace) error {
		info, ok, err := feed.GetVector(ctx, ws)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("vector: %w: none stored", model.ErrNotFound)
		}
		out = &info
		return nil
	})
	return out, err
}

// ListVector lists the atoms of the folders at level embed that have no
// vector yet, with the text the embedder filter.Sig reads.
func (m *Miner) ListVector(ctx context.Context, filter model.VectorFilter) ([]model.Atom, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	var out []model.Atom
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.ListVector(ctx, ws, filter)
		return err
	})
	return out, err
}
