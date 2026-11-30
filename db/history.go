package db

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// The journal ops of the named checkpoints: opMark names the head (see
// History.mark), opUnmark forgets a name again (History.unmark).
const (
	opMark   = "mark"
	opUnmark = "unmark"
)

// isChangeOp reports whether a journal op is a file change (not a marker or
// another event of the workspace).
func isChangeOp(op string) bool {
	switch model.ChangeOp(op) {
	case model.OpCreate, model.OpUpdate, model.OpDelete, model.OpMove:
		return true
	}
	return false
}

// History is the revertible change log of every mutation miner's DB methods
// make on disk. It is a view of the knowledge workspace's journal: each change
// is one hash-chained event whose before/after content lives in the blob store
// (knowledge.Workspace), so identical content is stored once and the log cannot be
// edited without the chain breaking (`knowledge.Workspace.Verify`).
type History struct {
	ws *knowledge.Workspace
}

// OpenHistory opens the journal of layout's knowledge folder, creating it on
// first use. The caller closes it with Close.
func OpenHistory(ctx context.Context, layout Layout) (*History, error) {
	ws, err := layout.OpenWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	return &History{ws: ws}, nil
}

// Workspace is the knowledge workspace behind the journal.
func (h *History) Workspace() *knowledge.Workspace { return h.ws }

// Close closes the workspace, pushing its catalog to the store when the
// journal changed.
func (h *History) Close(ctx context.Context) error { return h.ws.Close(ctx) }

// record appends one change durably before returning, so a crash right after
// a mutation never loses the log entry for it. Every mutating DB method calls
// this at its own choke point. model.OpCreate has no previous content and model.OpDelete
// no following content (an empty file is not an absent one).
func (h *History) record(ctx context.Context, op model.ChangeOp, path, destPath, oldContent, newContent, note string) (int64, error) {
	ev, err := h.ws.AppendChange(ctx, string(op), path, destPath,
		[]byte(oldContent), []byte(newContent), op != model.OpCreate, op != model.OpDelete, note)
	if err != nil {
		return 0, fmt.Errorf("failed to append history record: %w", err)
	}
	return ev.Seq, nil
}

// content loads the blob of hash, "" for the empty hash of an absent file.
func (h *History) content(ctx context.Context, hash string) (string, error) {
	if hash == "" {
		return "", nil
	}
	b, err := h.ws.Blobs.Get(ctx, hash)
	return string(b), err
}

// changeRecord turns a journal event into a model.Change with both snapshots
// loaded.
func (h *History) changeRecord(ctx context.Context, ev catalog.Event) (model.Change, error) {
	rec := model.Change{
		Seq: ev.Seq, Op: model.ChangeOp(ev.Op), Path: ev.Path, DestPath: ev.Dest,
		OldHash: ev.PrevBlob, NewHash: ev.Blob, Note: ev.Payload,
		Timestamp: time.Unix(0, ev.TS), Actor: ev.Actor, EventHash: ev.Hash,
	}
	var err error
	if rec.OldContent, err = h.content(ctx, ev.PrevBlob); err != nil {
		return rec, fmt.Errorf("history #%d: %w", ev.Seq, err)
	}
	if rec.NewContent, err = h.content(ctx, ev.Blob); err != nil {
		return rec, fmt.Errorf("history #%d: %w", ev.Seq, err)
	}
	return rec, nil
}

// records is changeRecord for every change event of evs, skipping markers.
func (h *History) records(ctx context.Context, evs []catalog.Event) ([]model.Change, error) {
	out := make([]model.Change, 0, len(evs))
	for _, ev := range evs {
		if !isChangeOp(ev.Op) {
			continue
		}
		rec, err := h.changeRecord(ctx, ev)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// GetChange fetches one change by sequence number.
func (h *History) GetChange(ctx context.Context, seq int64) (model.Change, error) {
	evs, err := h.ws.Events(ctx, catalog.EventFilter{FromSeq: seq, Limit: 1})
	if err != nil {
		return model.Change{}, err
	}
	if len(evs) == 0 || evs[0].Seq != seq || !isChangeOp(evs[0].Op) {
		return model.Change{}, fmt.Errorf("change #%d: %w (list change lists them)", seq, model.ErrNotFound)
	}
	return h.changeRecord(ctx, evs[0])
}

// pathEvents are the change events that touch path (as source or destination),
// oldest first.
func (h *History) pathEvents(ctx context.Context, path string) ([]catalog.Event, error) {
	evs, err := h.ws.Events(ctx, catalog.EventFilter{PathPrefix: path})
	if err != nil {
		return nil, err
	}
	var out []catalog.Event
	for _, ev := range evs {
		if isChangeOp(ev.Op) && (ev.Path == path || ev.Dest == path) {
			out = append(out, ev)
		}
	}
	return out, nil
}

// ListChange returns the recorded changes filter selects, in chronological
// order.
func (h *History) ListChange(ctx context.Context, filter model.ChangeFilter) ([]model.Change, error) {
	var evs []catalog.Event
	var err error
	if filter.Path != "" {
		evs, err = h.pathEvents(ctx, filter.Path)
	} else {
		evs, err = h.ws.Events(ctx, catalog.EventFilter{FromSeq: filter.After + 1})
	}
	if err != nil {
		return nil, err
	}
	kept := evs[:0]
	for _, ev := range evs {
		if ev.Seq > filter.After {
			kept = append(kept, ev)
		}
	}
	return h.records(ctx, kept)
}

// Head returns the sequence number of the most recent journal event, or 0 if
// nothing has been recorded yet. Combined with Changes(After: head), this
// lets a caller that is about to run a mutation snapshot "nothing happened
// yet" beforehand and recover exactly what did happen afterward.
func (h *History) Head(ctx context.Context) int64 {
	evs, err := h.ws.Events(ctx, catalog.EventFilter{})
	if err != nil || len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].Seq
}

// LastChange returns the sequence number of the most recent file change, 0 if
// none was recorded. It differs from Head: the journal also holds markers and
// the events of the workspace (the index records its own), which are no
// change GetChange could show.
func (h *History) LastChange(ctx context.Context) int64 {
	evs, err := h.ws.Events(ctx, catalog.EventFilter{})
	if err != nil {
		return 0
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if isChangeOp(evs[i].Op) {
			return evs[i].Seq
		}
	}
	return 0
}

// CreateMarker names the current head of the history, to list the changes
// since (ListChange with After) or revert to it later (DB.RevertMarker) --
// e.g. `create marker last-working-state` right after confirming a build
// passes. Marking an existing name moves it.
func (h *History) CreateMarker(ctx context.Context, name string) error {
	_, err := h.ws.Append(ctx, catalog.Event{Op: opMark, Path: name, Payload: strconv.FormatInt(h.Head(ctx), 10)})
	return err
}

// DeleteMarker forgets the marker name: it is no longer listed and can no
// longer be reverted to. The changes since are not touched. A name that is no
// marker is an error.
func (h *History) DeleteMarker(ctx context.Context, name string) error {
	if _, ok := h.ListMarker(ctx)[name]; !ok {
		return fmt.Errorf("marker %q: %w (list marker lists them)", name, model.ErrNotFound)
	}
	_, err := h.ws.Append(ctx, catalog.Event{Op: opUnmark, Path: name})
	return err
}

// ListMarker returns the current marker -> sequence map: every marked name in
// journal order, without the ones deleted since.
func (h *History) ListMarker(ctx context.Context) map[string]int64 {
	out := map[string]int64{}
	evs, err := h.ws.Events(ctx, catalog.EventFilter{})
	if err != nil {
		return out
	}
	for _, ev := range evs {
		switch ev.Op {
		case opMark:
			if n, err := strconv.ParseInt(ev.Payload, 10, 64); err == nil {
				out[ev.Path] = n
			}
		case opUnmark:
			delete(out, ev.Path)
		}
	}
	return out
}

// GetMarker resolves a marker name or a literal sequence number to a sequence
// number.
func (h *History) GetMarker(ctx context.Context, nameOrSeq string) (int64, error) {
	if seq, ok := h.ListMarker(ctx)[nameOrSeq]; ok {
		return seq, nil
	}
	if seq, err := strconv.ParseInt(nameOrSeq, 10, 64); err == nil {
		return seq, nil
	}
	return 0, fmt.Errorf("marker %q: %w: no marker of that name and no sequence number (list marker lists them)", nameOrSeq, model.ErrNotFound)
}

// lastSeqFor is the seq of the latest change touching path, 0 if none.
func (h *History) lastSeqFor(ctx context.Context, path string) (int64, error) {
	evs, err := h.pathEvents(ctx, path)
	if err != nil || len(evs) == 0 {
		return 0, err
	}
	return evs[len(evs)-1].Seq, nil
}

// stateAsOf reconstructs path's content as of the change at-or-immediately-
// before target, by walking that file's own chain. exists reports whether the
// file existed at all at that point -- false means the caller should remove it
// rather than write empty content.
func (h *History) stateAsOf(ctx context.Context, path string, target int64) (content string, exists bool, err error) {
	evs, err := h.pathEvents(ctx, path)
	if err != nil {
		return "", false, err
	}
	var last *catalog.Event
	for i := range evs {
		if evs[i].Seq > target {
			break
		}
		last = &evs[i]
	}

	if last == nil {
		// No tracked change at or before target. This is NOT automatically
		// "it didn't exist yet" -- miner is routinely pointed at a codebase
		// that already existed before the journal started. Only a path whose
		// first-ever record created it (an model.OpCreate, or a move that first
		// introduced it as a destination) can be said not to have existed.
		if len(evs) == 0 {
			return "", false, nil
		}
		first := evs[0]
		if first.Dest == path && first.Path != path {
			return "", false, nil
		}
		c, err := h.content(ctx, first.PrevBlob)
		return c, model.ChangeOp(first.Op) != model.OpCreate, err
	}

	switch {
	case model.ChangeOp(last.Op) == model.OpDelete && last.Path == path:
		return "", false, nil
	case model.ChangeOp(last.Op) == model.OpMove && last.Path == path:
		return "", false, nil // relocated away as of target
	}
	c, err := h.content(ctx, last.Blob)
	return c, true, err
}

// filesTouchedAfter returns every file path with at least one recorded change
// after target, i.e. everything a RevertMarker(target) would need to touch.
func (h *History) filesTouchedAfter(ctx context.Context, target int64) ([]string, error) {
	evs, err := h.ws.Events(ctx, catalog.EventFilter{FromSeq: target + 1})
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, ev := range evs {
		if !isChangeOp(ev.Op) {
			continue
		}
		set[ev.Path] = true
		if ev.Dest != "" {
			set[ev.Dest] = true
		}
	}
	touched := make([]string, 0, len(set))
	for p := range set {
		touched = append(touched, p)
	}
	sort.Strings(touched)
	return touched, nil
}
