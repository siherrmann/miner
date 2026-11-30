package miner

import (
	"context"

	gwmodel "github.com/siherrmann/graphWriter/model"

	"github.com/siherrmann/miner/model"
)

// GetGraph draws the graph of one level around filter.Root: the folders or
// the files directly inside it with the calls between them, or the symbols of
// a file (one symbol's callers and callees for a file:Name).
func (m *Miner) GetGraph(ctx context.Context, filter model.GraphFilter) (gwmodel.Graph, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return gwmodel.Graph{}, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return gwmodel.Graph{}, err
	}
	return d.GetGraph(ctx, filter.Root, filter.Level)
}

// GetTree draws the folder tree below filter.Root with the descriptors, down
// to filter.Depth folder levels.
func (m *Miner) GetTree(ctx context.Context, filter model.TreeFilter) (gwmodel.Graph, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return gwmodel.Graph{}, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return gwmodel.Graph{}, err
	}
	return d.GetTree(ctx, filter.Root, filter.Depth, filter.Symbols)
}
