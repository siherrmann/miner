package miner

import (
	"context"
	"slices"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// UpdateType replaces the whole type t.Ref names, its doc comment included,
// with t.Source. It returns t with Node, the declaration as it was.
func (m *Miner) UpdateType(ctx context.Context, t *model.Type) (*model.Type, error) {
	if err := model.Validate(t, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) (err error) {
		t.Node, err = d.UpdateType(ctx, t.Ref, t.Source)
		return err
	}); err != nil {
		return nil, err
	}
	return t, nil
}

// DeleteType removes the type ref names, with its doc comment, and returns
// the declaration as it was.
func (m *Miner) DeleteType(ctx context.Context, ref string) (*model.Node, error) {
	var node *model.Node
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		node, err = d.DeleteType(ctx, ref)
		return err
	})
	return node, err
}

// GetType looks up the type ref names (a bare name, or file:Name to pick one
// of several) and reads its source.
func (m *Miner) GetType(ctx context.Context, ref string) (*model.Type, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	node, err := d.GetType(ref)
	if err != nil {
		return nil, err
	}
	src, err := d.Source(ctx, node)
	if err != nil {
		return nil, err
	}
	return &model.Type{Ref: ref, Source: src, Node: node}, nil
}

// ListType lists the names of the types of the index, interfaces included,
// sorted.
func (m *Miner) ListType(ctx context.Context) ([]string, error) {
	types, err := m.ListName(ctx, model.NameFilter{Kind: "type"})
	if err != nil {
		return nil, err
	}
	ifaces, err := m.ListName(ctx, model.NameFilter{Kind: "interface"})
	if err != nil {
		return nil, err
	}
	out := append(types, ifaces...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// MoveType moves the type ref names, with its doc comment, into the file after
// line after, and returns it at its new place.
func (m *Miner) MoveType(ctx context.Context, ref, file string, after int) (*model.Type, error) {
	out := &model.Type{Ref: ref}
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		out.Node, err = d.MoveType(ctx, ref, file, after)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListMethod lists the methods of the type typeRef names, matched by the bare
// name of their receiver.
func (m *Miner) ListMethod(ctx context.Context, typeRef string) (*model.MethodList, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListMethod(typeRef), nil
}
