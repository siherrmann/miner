package miner

import (
	"context"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// UpdateComment writes the doc comment of the declaration c.Ref, or with
// c.Batch the doc comments of several declarations of the file c.Ref. It
// returns c with Node, or with Done and NotFound for a batch.
func (m *Miner) UpdateComment(ctx context.Context, c *model.Comment) (*model.Comment, error) {
	if err := model.Validate(c, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) (err error) {
		_, err = d.UpdateComment(ctx, c)
		return err
	}); err != nil {
		return nil, err
	}
	return c, nil
}

// DeleteComment deletes the comments of the file or folder scope (with
// opts.DocOnly only the doc comments above declarations). Directives to a tool
// are kept.
func (m *Miner) DeleteComment(ctx context.Context, scope string, opts model.CommentOptions) (*model.CommentsDeleted, error) {
	var out *model.CommentsDeleted
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		out, err = d.DeleteComment(ctx, scope, opts)
		return err
	})
	return out, err
}
