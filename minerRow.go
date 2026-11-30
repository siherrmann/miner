package miner

import (
	"context"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// CreateRow stores the token rows of atoms under the signature sig (all of one
// width; the first rows stored name it) and returns how many were stored.
func (m *Miner) CreateRow(ctx context.Context, sig string, rows []model.Row) (int, error) {
	if err := model.Validate(&model.Recall{Sig: sig}, model.TagUpdate); err != nil {
		return 0, err
	}
	items := make([]feed.AtomRows, len(rows))
	for i := range rows {
		if err := model.Validate(&rows[i], model.TagCreate); err != nil {
			return 0, err
		}
		r := rows[i]
		items[i] = feed.AtomRows{Atom: model.RowAtom{Atom: model.Atom{Hash: r.Hash}, Head: r.Head}, Tokens: r.Tokens, Rows: r.Rows}
	}
	n := 0
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		n, err = feed.CreateRow(ctx, ws, sig, items)
		return err
	})
	return n, err
}

// ListRow lists the atoms of the scope filter selects with the head they are
// read with; with filter.Pending only those without rows under filter.Sig.
func (m *Miner) ListRow(ctx context.Context, filter model.RowFilter) ([]model.RowAtom, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	var out []model.RowAtom
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.ListRow(ctx, ws, filter)
		return err
	})
	return out, err
}

// OpenRow maps the rows under filter.Sig of every atom of the scope filter
// selects; the caller closes the view. Atoms without rows are a
// *feed.MissingRowsError.
func (m *Miner) OpenRow(ctx context.Context, filter model.RowFilter) (*feed.RowView, error) {
	if err := model.Validate(&model.Recall{Sig: filter.Sig}, model.TagUpdate); err != nil {
		return nil, err
	}
	var out *feed.RowView
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = feed.OpenRow(ctx, ws, filter.Sig, filter)
		return err
	})
	return out, err
}
