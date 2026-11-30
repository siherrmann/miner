package miner

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// CreateMarker names the current head of the history mk.Name, to list the
// changes since or revert to it later. Marking an existing name moves it.
func (m *Miner) CreateMarker(ctx context.Context, mk *model.Marker) (*model.Marker, error) {
	if err := model.Validate(mk, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.journal(ctx, func(d *db.DB) error { return d.History.CreateMarker(ctx, mk.Name) }); err != nil {
		return nil, err
	}
	return m.GetMarker(ctx, mk.Name)
}

// DeleteMarker forgets the marker name; the changes since are not touched.
func (m *Miner) DeleteMarker(ctx context.Context, name string) error {
	return m.journal(ctx, func(d *db.DB) error { return d.History.DeleteMarker(ctx, name) })
}

// GetMarker resolves name, a marker or a sequence number of the history, to
// the sequence number it names (Name stays "" for a sequence number). One
// that names no point of the history is model.ErrNotFound.
func (m *Miner) GetMarker(ctx context.Context, name string) (*model.Marker, error) {
	var out *model.Marker
	err := m.history(ctx, func(h *db.History) error {
		seq, err := h.GetMarker(ctx, name)
		if err != nil {
			return err
		}
		if head := h.Head(ctx); seq < 0 || seq > head {
			return fmt.Errorf("marker %q: %w: the history ends at #%d", name, model.ErrNotFound, head)
		}
		out = &model.Marker{Seq: seq}
		if _, ok := h.ListMarker(ctx)[name]; ok {
			out.Name = name
		}
		return nil
	})
	if err == nil && out == nil {
		err = fmt.Errorf("marker %q: %w: no history recorded yet", name, model.ErrNotFound)
	}
	return out, err
}

// ListMarker lists the markers of the history, oldest first.
func (m *Miner) ListMarker(ctx context.Context) ([]model.Marker, error) {
	var out []model.Marker
	err := m.history(ctx, func(h *db.History) error {
		for name, seq := range h.ListMarker(ctx) {
			out = append(out, model.Marker{Name: name, Seq: seq})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq {
			return out[i].Seq < out[j].Seq
		}
		return out[i].Name < out[j].Name
	})
	return out, err
}

// RevertMarker brings every file changed after the marker (or sequence
// number) name back to how it was there and returns the files it changed; a
// file already as it was there is left alone.
func (m *Miner) RevertMarker(ctx context.Context, name string) ([]string, error) {
	var touched []string
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		touched, err = d.RevertMarker(ctx, name)
		return err
	})
	return touched, err
}

// GetChange reads the change seq of the history with the content before and
// after it. A seq that is no change of the history is model.ErrNotFound.
func (m *Miner) GetChange(ctx context.Context, seq int64) (*model.Change, error) {
	var out *model.Change
	err := m.history(ctx, func(h *db.History) error {
		ch, err := h.GetChange(ctx, seq)
		out = &ch
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case out == nil:
		return nil, fmt.Errorf("change #%d: %w: no history recorded yet", seq, model.ErrNotFound)
	}
	return out, nil
}

// ListChange lists the changes of the history the filter lets through, oldest
// first.
func (m *Miner) ListChange(ctx context.Context, filter model.ChangeFilter) ([]model.Change, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	var out []model.Change
	err := m.history(ctx, func(h *db.History) (err error) {
		out, err = h.ListChange(ctx, filter)
		return err
	})
	return out, err
}

// RevertChange undoes the change seq, the latest change of its file, and
// returns the file.
func (m *Miner) RevertChange(ctx context.Context, seq int64) (string, error) {
	var path string
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		path, err = d.RevertChange(ctx, seq)
		return err
	})
	return path, err
}

// history runs fn on the history without the lock, for reads. A project that
// has recorded nothing yet has an empty history; reading it creates none.
func (m *Miner) history(ctx context.Context, fn func(h *db.History) error) (err error) {
	exists, err := m.layout.HistoryExists(ctx)
	if err != nil || !exists {
		return err
	}
	h, err := db.OpenHistory(ctx, m.layout)
	if err != nil {
		return fmt.Errorf("open the history: %w", err)
	}
	defer func() { err = errors.Join(err, h.Close(ctx)) }()
	return fn(h)
}
