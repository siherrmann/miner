package miner

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// ListAtom lists the atoms of the catalog the filter lets through, each
// content hash once, in path order.
func (m *Miner) ListAtom(ctx context.Context, filter model.AtomFilter) ([]model.Atom, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	var out []model.Atom
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.ListAtom(ctx, ws, filter)
		return err
	})
	return out, err
}

// ListUnit turns the atoms of the filter into the units a reader is shown: the
// whole declaration they lie in, or the atom itself, in the order of their
// first atom.
func (m *Miner) ListUnit(ctx context.Context, filter model.UnitFilter) ([]model.Unit, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	if len(filter.Hashes) != len(filter.Paths) {
		return nil, fmt.Errorf("%w: %d hashes, %d paths", model.ErrInvalid, len(filter.Hashes), len(filter.Paths))
	}
	atoms := make([]model.Atom, len(filter.Hashes))
	for i := range atoms {
		atoms[i] = model.Atom{Hash: filter.Hashes[i], Path: filter.Paths[i]}
	}
	var out []model.Unit
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.ListUnit(ctx, ws, filter.Dir, atoms, filter.MaxChars)
		return err
	})
	return out, err
}
