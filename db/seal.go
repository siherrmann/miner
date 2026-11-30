package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// Seals decides whether a path may be changed and changes what is sealed. It
// is implemented by knowledge.Guard (the seal attribute of the knowledge workspace);
// a nil Seals allows every change, like a nil Blacklist, and cannot seal
// anything.
type Seals interface {
	// CheckWrite refuses a create/update/delete of path itself.
	CheckWrite(ctx context.Context, path, op string) error
	// CheckTree refuses an operation on path as a whole (delete, move): it
	// fails when path or anything below it is sealed.
	CheckTree(ctx context.Context, path, op string) error
	// Seal seals the folder or file at path.
	Seal(ctx context.Context, path string) error
	// SetSeal sets the own seal value of path to open or to "" (inherit from
	// its folder). Lifting a seal takes an explicit open.
	SetSeal(ctx context.Context, path, own string) error
}

// sealFlag is the command line flag that sets the seal s.
func sealFlag(s string) string {
	if s == model.SealSealed {
		return "seal"
	}
	return s
}

// UpdateFolder changes the attributes of the folder f.Path ("" or "." is the
// root) that f sets: its seal (model.SealSealed makes everything below it read-only
// for every mutation, model.SealOpen lifts the seal (the only way to), model.SealInherit
// drops the folder's own value so it follows its parent), its density level,
// its pipeline and its memory-head flag (knowledge.Attrs: "" leaves one as it
// is, knowledge.Inherit drops the folder's own value). The seal is set first,
// then the other attributes in one change of the workspace, each journaled; a
// value the folder already has changes nothing. The root cannot be sealed. A
// file is refused with the command that seals one.
func (db *DB) UpdateFolder(ctx context.Context, f *model.Folder) error {
	path := f.Path
	if f.Seal == "" && f.Level == "" && f.Pipeline == "" && f.Head == "" {
		return fmt.Errorf("nothing to change on %s: say --seal, --open, --inherit, --level or --pipeline", path)
	}
	clean, err := store.Clean(path)
	if err != nil {
		return err
	}
	info, err := db.Layout.Store.Stat(ctx, clean)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// The scope of documents an application handed in (CreateDoc) is a
		// folder of the workspace with no folder in the store.
		known, kerr := db.workspaceFolder(ctx, clean)
		if kerr != nil {
			return kerr
		}
		if !known {
			return fmt.Errorf("failed to stat %s: %w", path, err)
		}
		info.Dir = true
	case err != nil:
		return fmt.Errorf("failed to stat %s: %w", path, err)
	}
	if !info.Dir {
		if f.Seal != "" {
			return fmt.Errorf("%s is a file -- use: update file %s --%s", path, path, sealFlag(f.Seal))
		}
		return fmt.Errorf("%s is a file: the level, the pipeline and the head flag belong to folders", path)
	}
	if f.Seal != "" {
		if err := db.setSeal(ctx, clean, f.Seal); err != nil {
			return err
		}
	}
	if f.Level == "" && f.Pipeline == "" && f.Head == "" {
		return nil
	}
	return db.setFolderAttr(clean, func(ws *knowledge.Workspace) error {
		return ws.UpdateAttrs(ctx, clean, knowledge.Attrs{Level: f.Level, Pipeline: f.Pipeline, Head: f.Head})
	})
}

// workspaceFolder reports whether the knowledge workspace knows path as a
// folder; without the workspace it knows none.
func (db *DB) workspaceFolder(ctx context.Context, path string) (bool, error) {
	if db.History == nil {
		return false, nil
	}
	folders, err := db.History.Workspace().ListFolder(ctx, path)
	if err != nil {
		return false, err
	}
	for _, f := range folders {
		if f.Path == path {
			return true, nil
		}
	}
	return false, nil
}

// setSeal applies seal to path through the workspace, after the checks every
// change of the project passes: path stays within the project root and is not
// blacklisted.
func (db *DB) setSeal(ctx context.Context, path string, seal string) error {
	if db.Seals == nil {
		return fmt.Errorf("sealing %s needs the knowledge workspace (open the database for a mutation)", path)
	}
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	var err error
	switch seal {
	case model.SealSealed:
		err = db.Seals.Seal(ctx, path)
	case model.SealOpen:
		err = db.Seals.SetSeal(ctx, path, model.SealOpen)
	case model.SealInherit:
		err = db.Seals.SetSeal(ctx, path, "")
	default:
		return fmt.Errorf("unknown seal %q (sealed, open, inherit)", seal)
	}
	if errors.Is(err, catalog.ErrNotFound) {
		return fmt.Errorf("%s is not in the knowledge workspace yet (run 'index' first): %w", path, err)
	}
	return err
}

// sealWrite is the choke point every single-path mutation passes, next to the
// blacklist check.
func (db *DB) sealWrite(ctx context.Context, path, op string) error {
	if db.Seals == nil {
		return nil
	}
	return db.Seals.CheckWrite(ctx, path, op)
}

// sealTree is sealWrite for a folder or a file that is removed or moved as a
// whole.
func (db *DB) sealTree(ctx context.Context, path, op string) error {
	if db.Seals == nil {
		return nil
	}
	return db.Seals.CheckTree(ctx, path, op)
}

// sealed reports whether a change to path would be refused by a seal (for
// callers that skip and report rather than abort, like Replace).
func (db *DB) sealed(ctx context.Context, path string) bool {
	return db.sealWrite(ctx, path, "change") != nil
}
