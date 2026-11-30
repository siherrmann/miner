// Package knowledge is the knowledge workspace: a root folder whose files are
// content-addressed in a blob.Store and registered in a catalog.Catalog, with
// seal/pipeline attributes per folder and a hash-chained journal of everything
// that happens. The miner's change history is this journal.
//
// A workspace lives in a folder of a store.Store (normally .miner/knowledge of
// the project's store), the same for a folder on disk and for S3: the blobs
// are files of that folder, and the catalog (bbolt, which needs a real file)
// runs on a copy in a local cache folder that is pulled from the store when
// the workspace opens and pushed back when it closes having changed.
package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/cache"
)

// defaultRoot is the root id of the workspace's one root.
const defaultRoot = "."

// HeadDirName is the directory of the memory head store inside the local
// cache folder of the workspace (see Workspace.HeadDir). The miner writes
// nothing there: it only exports which atoms the head should hold (the
// documents under the folders with the head flag on, see UpdateAttrs and
// feed.ListAtom with model.AtomFilter.HeadOnly); modelrunner's knowledge/headsync
// writes the store, driven by the application.
const HeadDirName = "memhead"

// errInvalid is returned for a path, level or flag the workspace refuses
// before it touches the catalog.
var errInvalid = errors.New("knowledge: invalid")

// Workspace ties one root's catalog rows and blob store together.
type Workspace struct {
	RootID string
	Cat    *catalog.Catalog
	Blobs  *blob.Store
	// Project is the store of the project's files, which the catalog's paths
	// name. The caller of Open owns it; the workspace never closes it.
	Project store.Store
	Actor   string

	cache  *cache.Cache
	opened fileState // the local catalog file as Open left it
}

// fileState is what says whether a local file changed: its size and
// modification time.
type fileState struct {
	size  int64
	mtime int64
}

// stateOf describes the local file p; a missing file is the zero state.
func stateOf(p string) (fileState, error) {
	fi, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, fmt.Errorf("knowledge: %w", err)
	}
	return fileState{size: fi.Size(), mtime: fi.ModTime().UnixNano()}, nil
}

// Open opens (creating on first use) the workspace in the folder dir of the
// project store st, with its catalog in the local folder cacheDir. The
// catalog is pulled from the store first, when the store's copy changed.
// The caller closes the workspace with Close, which pushes a changed catalog.
func Open(ctx context.Context, st store.Store, dir, cacheDir string) (*Workspace, error) {
	dir, err := store.Clean(dir)
	if err != nil {
		return nil, err
	}
	c, err := cache.New(st, dir, cacheDir)
	if err != nil {
		return nil, err
	}
	if _, err := c.Pull(ctx, catalog.FileName); err != nil {
		return nil, err
	}
	local, err := c.Path(catalog.FileName)
	if err != nil {
		return nil, err
	}
	// Before catalog.Open: a catalog created now is a change Close pushes.
	opened, err := stateOf(local)
	if err != nil {
		return nil, err
	}
	cat, err := catalog.Open(filepath.Dir(local), 0)
	if err != nil {
		return nil, err
	}
	w := &Workspace{RootID: defaultRoot, Cat: cat, Blobs: blob.New(st, path.Join(dir, "blobs")), Project: st, Actor: defaultActor(), cache: c, opened: opened}
	if err := w.ensureRoot(ctx); err != nil {
		return nil, errors.Join(err, cat.Close())
	}
	return w, nil
}

// defaultActor is the name journal events carry when the caller sets none:
// the OS user (USERNAME on Windows, USER elsewhere), else "miner".
func defaultActor() string {
	if u := os.Getenv("USERNAME"); u != "" {
		return u
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "miner"
}

// ensureRoot creates the root folder entry of the workspace when it is missing.
func (w *Workspace) ensureRoot(ctx context.Context) error {
	missing := false
	if err := w.Cat.View(ctx, func(tx *catalog.Tx) error {
		_, err := tx.GetEntry(w.RootID, "")
		if errors.Is(err, catalog.ErrNotFound) {
			missing = true
			return nil
		}
		return err
	}); err != nil {
		return fmt.Errorf("root %q: %w", w.RootID, err)
	}
	if !missing {
		return nil
	}
	return w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		_, err := seal.EnsureRoot(tx, w.RootID, "", "")
		return err
	})
}

// Close closes the catalog and, when it changed since Open, pushes it to the
// store, so the next Open, here or on another machine, sees the change.
func (w *Workspace) Close(ctx context.Context) error {
	if err := w.Cat.Close(); err != nil {
		return fmt.Errorf("knowledge: close the catalog: %w", err)
	}
	local, err := w.cache.Path(catalog.FileName)
	if err != nil {
		return err
	}
	now, err := stateOf(local)
	if err != nil {
		return err
	}
	if now == w.opened {
		return nil
	}
	return w.cache.Push(ctx, catalog.FileName)
}

// HeadDir is the local folder of the memory head store (HeadDirName in the
// workspace's cache folder). It is local on purpose: modelrunner's
// knowledge/headsync writes it with plain file I/O, and what it holds is
// derived from the model on this machine, so it is never synced to the store.
func (w *Workspace) HeadDir() string { return filepath.Join(w.cache.Dir(), HeadDirName) }

// rowsDir is the folder of the token-row stores (core/rowstore) inside the
// workspace folder, and so inside its cache folder.
const rowsDir = "rows"

// OpenRow opens the token-row store of signature sig (core/rowstore) on the
// local cache, pulling its files from the store first when another writer
// changed them. A caller that puts rows ends with Close and then PushRows.
func (w *Workspace) OpenRow(ctx context.Context, sig string) (*rowstore.Store, error) {
	if sig == "" {
		return nil, fmt.Errorf("knowledge: rows: %w: empty signature", errInvalid)
	}
	for _, f := range rowstore.Files(sig) {
		if _, err := w.cache.Pull(ctx, rowsDir+"/"+f); err != nil {
			return nil, err
		}
	}
	root, err := w.cache.Path(rowsDir)
	if err != nil {
		return nil, err
	}
	return rowstore.Open(root, sig)
}

// PushRows uploads the files of the token-row store of signature sig to the
// store, after the rows were put and the row store closed.
func (w *Workspace) PushRows(ctx context.Context, sig string) error {
	for _, f := range rowstore.Files(sig) {
		local, err := w.cache.Path(rowsDir + "/" + f)
		if err != nil {
			return err
		}
		if _, err := os.Stat(local); errors.Is(err, os.ErrNotExist) {
			continue // no rows were put yet: no meta file
		}
		if err := w.cache.Push(ctx, rowsDir+"/"+f); err != nil {
			return err
		}
	}
	return nil
}

// Cache is the local cache of the workspace's folder, for the files that need
// a real file (the catalog, the token rows of core/feed).
func (w *Workspace) Cache() *cache.Cache { return w.cache }

// Clean normalizes a user path to the catalog form: slash separated, relative,
// no "." or "..". The root is "". Only the separator of the current system is
// turned into a slash: on Unix a backslash is part of a file name.
func Clean(p string) (string, error) {
	if strings.Contains(p, "\x00") {
		return "", fmt.Errorf("path %q contains a NUL byte: %w", p, errInvalid)
	}
	return strings.TrimPrefix(path.Clean("/"+filepath.ToSlash(p)), "/"), nil
}
