package miner

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/model"
)

// UpdateRecall makes r.Sig and r.Scope the rows the index keeps a cloud of for
// the curve selection (the next Index builds it once the rows of every atom of
// the scope and the background rows are handed in). It returns the recall
// with the state of its cloud.
func (m *Miner) UpdateRecall(ctx context.Context, r *model.Recall) (*model.Recall, error) {
	if err := model.Validate(r, model.TagUpdate); err != nil {
		return nil, err
	}
	scope := r.Scope
	scope.Sig, scope.Pending = "", false
	if err := m.feed(ctx, func(ws *knowledge.Workspace) error { return recall.UpdateRecall(ctx, ws, r.Sig, scope) }); err != nil {
		return nil, err
	}
	return m.GetRecall(ctx)
}

// GetRecall reads the configured signature and scope of the curve selection
// and the state of its cloud: what is handed in, what is missing and whether
// the cloud is current. Nothing configured is model.ErrNotFound.
func (m *Miner) GetRecall(ctx context.Context) (*model.Recall, error) {
	var out *model.Recall
	err := m.workspace(ctx, func(ws *knowledge.Workspace) error {
		cfg, st, ok, err := recall.GetRecall(ctx, ws)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("recall: %w: nothing is configured", model.ErrNotFound)
		}
		out = &model.Recall{
			Sig: cfg.Sig, Scope: cfg.Scope, Atoms: st.Atoms, MissingRows: st.MissingRows,
			MissingBackground: st.MissingBackground, Built: st.Built, Current: st.Current,
		}
		if st.MissingBackground {
			out.Background = recall.Background
		}
		return nil
	})
	return out, err
}

// CreateBackground stores the rows the model of b.Sig read out of the
// background question (recall.Background); rows stored before are replaced.
func (m *Miner) CreateBackground(ctx context.Context, b *model.Background) (*model.Background, error) {
	if err := model.Validate(b, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.feed(ctx, func(ws *knowledge.Workspace) error {
		return recall.CreateBackground(ctx, ws, b.Sig, b.Tokens, b.Rows)
	}); err != nil {
		return nil, err
	}
	return m.GetBackground(ctx, b.Sig)
}

// GetBackground reports whether the background rows of sig are still to be
// handed in (Pending), and then the question the model reads for them.
func (m *Miner) GetBackground(ctx context.Context, sig string) (*model.Background, error) {
	out := &model.Background{Sig: sig}
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out.Pending, err = recall.GetBackground(ctx, ws, sig)
		return err
	})
	if out.Pending {
		out.Question = recall.Background
	}
	return out, err
}
