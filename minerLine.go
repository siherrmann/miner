package miner

import (
	"context"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// CreateLine inserts l.Text into the file l.Path after line l.After (0 = at
// the top), leaving every other line as it is.
func (m *Miner) CreateLine(ctx context.Context, l *model.Line) (*model.Line, error) {
	if err := model.Validate(l, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) error { return d.CreateLine(ctx, l.Path, l.After, l.Text) }); err != nil {
		return nil, err
	}
	return l, nil
}

// UpdateLine replaces the lines l.Start..l.End (1-based, inclusive) of the
// file l.Path with l.Text.
func (m *Miner) UpdateLine(ctx context.Context, l *model.Line) (*model.Line, error) {
	if err := model.Validate(l, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) error { return d.UpdateLine(ctx, l.Path, l.Start, l.End, l.Text) }); err != nil {
		return nil, err
	}
	return l, nil
}

// DeleteLine removes the lines start..end (1-based, inclusive) of the file
// path.
func (m *Miner) DeleteLine(ctx context.Context, path string, start, end int) error {
	if err := model.Validate(&model.Line{Path: path, Start: start, End: end}, model.TagUpdate); err != nil {
		return err
	}
	return m.mutate(ctx, func(d *db.DB) error { return d.DeleteLine(ctx, path, start, end) })
}
