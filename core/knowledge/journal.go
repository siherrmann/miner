package knowledge

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/catalog"
)

// Append writes one event of this root, signed by the workspace actor when
// the event names none.
func (w *Workspace) Append(ctx context.Context, ev catalog.Event) (catalog.Event, error) {
	ev.Root = w.RootID
	if ev.Actor == "" {
		ev.Actor = w.Actor
	}
	var out catalog.Event
	err := w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		var err error
		out, err = tx.AppendEvent(ev)
		return err
	})
	return out, err
}

// AppendChange journals a content change: the bytes before and after are
// stored as blobs (deduplicated by hash) and the event carries only hashes.
// hasOld/hasNew say whether the file existed before/after (an empty file is
// not the same as an absent one).
func (w *Workspace) AppendChange(ctx context.Context, op, p, dest string, oldB, newB []byte, hasOld, hasNew bool, note string) (catalog.Event, error) {
	ev := catalog.Event{Op: op, Path: p, Dest: dest, Payload: note}
	var err error
	if hasOld {
		if ev.PrevBlob, err = w.Blobs.Put(ctx, oldB); err != nil {
			return ev, fmt.Errorf("journal %s %q: %w", op, p, err)
		}
	}
	if hasNew {
		if ev.Blob, err = w.Blobs.Put(ctx, newB); err != nil {
			return ev, fmt.Errorf("journal %s %q: %w", op, p, err)
		}
	}
	return w.Append(ctx, ev)
}

// Events lists journal events (the log of a folder via PathPrefix).
func (w *Workspace) Events(ctx context.Context, f catalog.EventFilter) ([]catalog.Event, error) {
	var out []catalog.Event
	err := w.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		out, err = tx.Events(w.RootID, f)
		return err
	})
	return out, err
}
