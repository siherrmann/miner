package miner

import (
	"context"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// UpdateFunction replaces the whole function f.Ref names, its doc comment
// included, with f.Source. It returns f with Node, the declaration as it was.
func (m *Miner) UpdateFunction(ctx context.Context, f *model.Function) (*model.Function, error) {
	if err := model.Validate(f, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) (err error) {
		f.Node, err = d.UpdateFunction(ctx, f.Ref, f.Source)
		return err
	}); err != nil {
		return nil, err
	}
	return f, nil
}

// DeleteFunction removes the function ref names, with its doc comment, and
// returns the declaration as it was.
func (m *Miner) DeleteFunction(ctx context.Context, ref string) (*model.Node, error) {
	var node *model.Node
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		node, err = d.DeleteFunction(ctx, ref)
		return err
	})
	return node, err
}

// GetFunction looks up the function ref names (a bare name, or file:Name to
// pick one of several) and reads its source.
func (m *Miner) GetFunction(ctx context.Context, ref string) (*model.Function, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	node, err := d.GetFunction(ref)
	if err != nil {
		return nil, err
	}
	src, err := d.Source(ctx, node)
	if err != nil {
		return nil, err
	}
	return &model.Function{Ref: ref, Source: src, Node: node}, nil
}

// ListFunction lists the names of the functions and methods of the index.
func (m *Miner) ListFunction(ctx context.Context) ([]string, error) {
	return m.ListName(ctx, model.NameFilter{Kind: "func"})
}

// MoveFunction moves the function ref names, with its doc comment, into the
// file after line after, and returns it at its new place.
func (m *Miner) MoveFunction(ctx context.Context, ref, file string, after int) (*model.Function, error) {
	out := &model.Function{Ref: ref}
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		out.Node, err = d.MoveFunction(ctx, ref, file, after)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
