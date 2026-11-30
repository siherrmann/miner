package miner

import (
	"context"
	"errors"
	"fmt"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// GetBlacklist reports whether the path is protected, and by which pattern:
// every mutation refuses it.
func (m *Miner) GetBlacklist(ctx context.Context, path string) (*model.Blacklist, error) {
	pattern, ok := m.db.Blacklist.Match(path)
	return &model.Blacklist{Path: path, Blacklisted: ok, Reason: pattern}, nil
}

// ListBlacklist lists the patterns of the protected paths, as written, and
// the blacklist file they are read from.
func (m *Miner) ListBlacklist(ctx context.Context) (*model.BlacklistPatterns, error) {
	_, err := m.layout.Store.Stat(ctx, m.layout.Blacklist())
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, fmt.Errorf("the blacklist file: %w", err)
	}
	return &model.BlacklistPatterns{Patterns: m.db.Blacklist.Sources(), File: m.layout.Blacklist(), Seeded: err == nil}, nil
}

// GetStatus reports whether the project is indexed and the latest change of
// its history (a marker or an index run is none).
func (m *Miner) GetStatus(ctx context.Context) (*model.Status, error) {
	indexed, err := m.layout.Indexed(ctx)
	if err != nil {
		return nil, err
	}
	out := &model.Status{Indexed: indexed}
	err = m.history(ctx, func(h *db.History) error {
		out.Head = h.LastChange(ctx)
		return nil
	})
	return out, err
}
