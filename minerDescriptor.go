package miner

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// CreateDescriptor records d.Text as what d.Path is for, when the path has no
// descriptor yet: stored for a folder or a file, the doc comment for a symbol
// that exists, planned (of the kind d.Kind) for one that does not.
func (m *Miner) CreateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error) {
	if err := model.Validate(d, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(database *db.DB) error {
		have, err := database.GetDescriptor(ctx, d.Path)
		if err == nil && have.Status != model.StatusMissing {
			return fmt.Errorf("descriptor of %s: %w (reword it with: update descriptor %s)", d.Path, model.ErrExists, d.Path)
		}
		_, _, err = database.UpdateDescriptor(ctx, d.Path, d.Text, db.DescriptorOptions{Kind: d.Kind})
		return err
	}); err != nil {
		return nil, err
	}
	return m.GetDescriptor(ctx, d.Path)
}

// UpdateDescriptor rewords the descriptor of d.Path with d.Text, or with
// d.Confirm keeps it as it is after the path changed.
func (m *Miner) UpdateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error) {
	if err := model.Validate(d, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(database *db.DB) error {
		_, _, err := database.UpdateDescriptor(ctx, d.Path, d.Text, db.DescriptorOptions{Kind: d.Kind, Confirm: d.Confirm})
		return err
	}); err != nil {
		return nil, err
	}
	return m.GetDescriptor(ctx, d.Path)
}

// DeleteDescriptor forgets the stored descriptor of ref (for a folder or a
// file everything stored under it too) and returns how many it forgot. A doc
// comment in code is left alone: DeleteComment deletes it. A ref without a
// stored descriptor is model.ErrNotFound.
func (m *Miner) DeleteDescriptor(ctx context.Context, ref string) (int, error) {
	n := 0
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		n, err = d.DeleteDescriptor(ctx, ref)
		if err == nil && n == 0 {
			return fmt.Errorf("descriptor %q: %w", ref, model.ErrNotFound)
		}
		return err
	})
	return n, err
}

// GetDescriptor reports what ref is for and whether that can still be trusted.
func (m *Miner) GetDescriptor(ctx context.Context, ref string) (*model.Descriptor, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	got, err := d.GetDescriptor(ctx, ref)
	if err != nil {
		return nil, err
	}
	return descriptorOf(got), nil
}

// ListDescriptor lists the descriptors the filter lets through.
func (m *Miner) ListDescriptor(ctx context.Context, filter model.DescriptorFilter) ([]model.Descriptor, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	all, err := d.ListDescriptor(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]model.Descriptor, len(all))
	for i, x := range all {
		out[i] = *descriptorOf(x)
	}
	return out, nil
}

// descriptorOf is the model object of a descriptor as the database reads it.
func descriptorOf(d db.Described) *model.Descriptor {
	return &model.Descriptor{Path: d.Path, Kind: d.Kind, Text: d.Text, Status: d.Status, Source: d.Source}
}
