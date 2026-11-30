package db

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/model"
)

// RevertChange undoes a single change by sequence number, git-revert style:
// it applies the inverse on top of the file's *current* state rather than
// blindly restoring a snapshot, and records the revert itself as a new
// history entry (so a revert is itself revertible, and the log never
// mutates, only grows).
//
// Only the latest recorded change to a file can be safely reverted this way
// -- restoring "the old content" out from under a file that was edited again
// afterward would silently clobber that later edit. Reverting an older
// change is refused with a pointer to RevertMarker, which discards
// everything after a point in time instead of trying to splice one change
// back out of the middle of a file's history.
func (db *DB) RevertChange(ctx context.Context, seq int64) (string, error) {
	if db.History == nil {
		return "", fmt.Errorf("history is not enabled for this DB")
	}
	rec, err := db.History.GetChange(ctx, seq)
	if err != nil {
		return "", err
	}

	path := rec.Path
	if rec.Op == model.OpMove {
		path = rec.DestPath
	}
	last, err := db.History.lastSeqFor(ctx, path)
	if err != nil {
		return "", err
	}
	if last != seq {
		return "", fmt.Errorf("change #%d is not the latest change to %s -- reverting it would clobber later edits; use 'revert marker' to go back to a point in time instead", seq, path)
	}
	if err := db.Blacklist.Check(path); err != nil {
		return "", err
	}
	if err := db.sealWrite(ctx, path, "revert"); err != nil {
		return "", err
	}

	note := fmt.Sprintf("revert of #%d", seq)
	switch rec.Op {
	case model.OpCreate:
		if err := db.Layout.Store.Delete(ctx, path); err != nil {
			return "", fmt.Errorf("failed to remove %s: %w", path, err)
		}
		db.cleaner.PurgeFile(db, path)
		if _, err := db.History.record(ctx, model.OpDelete, path, "", rec.NewContent, "", note); err != nil {
			return "", err
		}
	case model.OpDelete:
		if err := db.Layout.Store.Write(ctx, path, []byte(rec.OldContent)); err != nil {
			return "", err
		}
		if err := db.parseFile(ctx, path); err != nil {
			return "", err
		}
		if _, err := db.History.record(ctx, model.OpCreate, path, "", "", rec.OldContent, note); err != nil {
			return "", err
		}
	case model.OpUpdate:
		if err := db.Layout.Store.Write(ctx, path, []byte(rec.OldContent)); err != nil {
			return "", err
		}
		db.cleaner.PurgeFile(db, path)
		if err := db.parseFile(ctx, path); err != nil {
			return "", err
		}
		if _, err := db.History.record(ctx, model.OpUpdate, path, "", rec.NewContent, rec.OldContent, note); err != nil {
			return "", err
		}
	case model.OpMove:
		if err := db.Layout.Store.Move(ctx, rec.DestPath, rec.Path); err != nil {
			return "", fmt.Errorf("failed to move %s back to %s: %w", rec.DestPath, rec.Path, err)
		}
		db.cleaner.PurgeFile(db, rec.DestPath)
		if err := db.parseFile(ctx, rec.Path); err != nil {
			return "", err
		}
		if _, err := db.History.record(ctx, model.OpMove, rec.DestPath, rec.Path, rec.NewContent, rec.NewContent, note); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("unknown change op %q", rec.Op)
	}

	return path, nil
}

// RevertMarker restores every file touched since markerOrSeq to its state
// as of that point, discarding everything after unconditionally -- the "big
// revert" to a known-good state (e.g. `create marker last-working-state` now,
// `revert marker last-working-state` later). Unlike RevertChange this
// never conflicts with later edits, because it doesn't try to keep any of
// them.
//
// It returns the files it changed: one that already is as it was at that
// point is not written again and gets no record, so a second revert to the
// same marker changes nothing. The whole operation is refused upfront
// (nothing is touched) if any affected file is blacklisted, matching DeleteFolder/MoveFolder's "don't leave
// a half-done tree" policy.
func (db *DB) RevertMarker(ctx context.Context, markerOrSeq string) ([]string, error) {
	if db.History == nil {
		return nil, fmt.Errorf("history is not enabled for this DB")
	}
	target, err := db.History.GetMarker(ctx, markerOrSeq)
	if err != nil {
		return nil, err
	}

	touched, err := db.History.filesTouchedAfter(ctx, target)
	if err != nil {
		return nil, err
	}
	for _, path := range touched {
		if err := db.Blacklist.Check(path); err != nil {
			return nil, err
		}
		if err := db.sealWrite(ctx, path, "revert"); err != nil {
			return nil, err
		}
	}

	note := fmt.Sprintf("revert marker %s (seq #%d)", markerOrSeq, target)
	var reverted []string
	for _, path := range touched {
		content, existed, err := db.History.stateAsOf(ctx, path, target)
		if err != nil {
			return reverted, err
		}

		last, err := db.History.lastSeqFor(ctx, path)
		if err != nil {
			return reverted, err
		}
		oldContent, exists, err := db.History.stateAsOf(ctx, path, last)
		if err != nil {
			return reverted, err
		}
		// A file already as it was at the marker (moved or deleted away
		// again, or reverted before) is left alone: no write, no record.
		if existed == exists && content == oldContent {
			continue
		}

		if !existed {
			if err := db.Layout.Store.Delete(ctx, path); err != nil {
				return reverted, fmt.Errorf("failed to remove %s: %w", path, err)
			}
			db.cleaner.PurgeFile(db, path)
			if _, err := db.History.record(ctx, model.OpDelete, path, "", oldContent, "", note); err != nil {
				return reverted, err
			}
		} else {
			if err := db.Layout.Store.Write(ctx, path, []byte(content)); err != nil {
				return reverted, err
			}
			db.cleaner.PurgeFile(db, path)
			if err := db.parseFile(ctx, path); err != nil {
				return reverted, err
			}
			if _, err := db.History.record(ctx, model.OpUpdate, path, "", oldContent, content, note); err != nil {
				return reverted, err
			}
		}
		reverted = append(reverted, path)
	}

	return reverted, nil
}
