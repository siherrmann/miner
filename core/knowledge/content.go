package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
)

// ErrChanged is returned by ReadTree for a project file whose bytes are no
// longer the ones the catalog recorded: it changed since the last index run.
var ErrChanged = errors.New("knowledge: changed in the project since the last index run (run 'index')")

// ReadTree reads the project file p (a catalog path) below the folder dir of
// the project store (a store path, "" = the project root), verified against
// hash: the bytes of a document the catalog keeps in the working tree
// (store=tree, code) instead of in the blob store.
func (w *Workspace) ReadTree(ctx context.Context, dir, p, hash string) ([]byte, error) {
	data, err := w.Project.Read(ctx, path.Join(dir, p))
	if err != nil {
		return nil, fmt.Errorf("knowledge: read %s: %w", p, err)
	}
	if blob.Sum(data) != hash {
		return nil, fmt.Errorf("%w: %s", ErrChanged, p)
	}
	return data, nil
}

// PutResult describes what Put did.
type PutResult struct {
	Op       string // "add", "update" or "noop"
	Path     string
	Blob     string
	PrevBlob string
}

// cleanBelowRoot is Clean for an operation that needs a path below the root:
// the root itself is refused, what names the operand in the error.
func cleanBelowRoot(p, what string) (string, error) {
	c, err := Clean(p)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	if c == "" {
		return "", fmt.Errorf("%s %q is the root: %w", what, p, errInvalid)
	}
	return c, nil
}

// adjustRefs adds delta to the reference count of a blob row (creating the
// row on first use, never below zero) and returns the new count.
func adjustRefs(tx *catalog.Tx, root, hash string, size int64, delta int) (int, error) {
	b, err := tx.GetBlob(root, hash)
	if errors.Is(err, catalog.ErrNotFound) {
		b = catalog.BlobRow{Root: root, Hash: hash, Size: size}
	} else if err != nil {
		return 0, err
	}
	b.Refs += delta
	if b.Refs < 0 {
		b.Refs = 0
	}
	return b.Refs, tx.PutBlob(b)
}

// Put adds a file or, when the path exists with other bytes, records a new
// version of it (same identity, new hash: the old blob stays, a "supersedes"
// link and an "update" event are written, the old version's derived links are
// retracted when nothing else uses it). Identical bytes are a no-op. Sealed
// trees refuse both.
func (w *Workspace) Put(ctx context.Context, p string, data []byte, version string) (PutResult, error) {
	p, err := cleanBelowRoot(p, "file path")
	if err != nil {
		return PutResult{}, err
	}
	hash, err := w.Blobs.Put(ctx, data)
	if err != nil {
		return PutResult{}, err
	}
	res := PutResult{Path: p, Blob: hash}
	err = w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if err := seal.CheckWrite(tx, w.RootID, p, "write"); err != nil {
			return err
		}
		old, gerr := tx.GetEntry(w.RootID, p)
		switch {
		case gerr == nil && old.Kind == catalog.KindFolder:
			return fmt.Errorf("%q is a folder: %w", p, errInvalid)
		case gerr == nil && old.Blob == hash:
			res.Op = "noop"
			if old.Size != int64(len(data)) || (version != "" && old.Version != version) {
				old.Size, old.Version = int64(len(data)), version
				return tx.UpdateEntry(old)
			}
			return nil
		case gerr != nil && !errors.Is(gerr, catalog.ErrNotFound):
			return gerr
		}
		if err := seal.EnsureFolders(tx, w.RootID, catalog.Parent(p)); err != nil {
			return err
		}
		e := catalog.Entry{Root: w.RootID, Path: p, Kind: catalog.KindFile, Blob: hash, Size: int64(len(data)), Version: version}
		if gerr == nil { // update: keep the own attributes
			e = old
			e.Blob, e.Size, e.Version = hash, int64(len(data)), version
		} else if err := seal.Inherit(tx, &e); err != nil {
			return err
		}
		if _, err := adjustRefs(tx, w.RootID, hash, int64(len(data)), 1); err != nil {
			return err
		}
		ev := catalog.Event{Root: w.RootID, Actor: w.Actor, Op: "add", Path: p, Blob: hash}
		if gerr == nil {
			res.Op, res.PrevBlob = "update", old.Blob
			ev.Op, ev.PrevBlob = "update", old.Blob
			refs, err := adjustRefs(tx, w.RootID, old.Blob, old.Size, -1)
			if err != nil {
				return err
			}
			if refs == 0 {
				if _, err := tx.DeleteLinksBySrc(w.RootID, old.Blob, "supersedes"); err != nil {
					return err
				}
			}
			if err := tx.UpdateEntry(e); err != nil {
				return err
			}
		} else {
			res.Op = "add"
			if err := tx.InsertEntry(e); err != nil {
				return err
			}
		}
		if _, err := tx.AppendEvent(ev); err != nil {
			return err
		}
		if res.Op == "update" {
			// supersedes: new version -> old version (the old bytes stay).
			return tx.ReplaceLinks(w.RootID, "supersedes", hash, []catalog.Link{{
				Dst: res.PrevBlob, DstKind: "blob", Qualifier: p, Resolved: true,
			}})
		}
		return nil
	})
	return res, err
}

// subtree is top followed by everything below it, parents first.
func subtree(tx *catalog.Tx, root string, top catalog.Entry) ([]catalog.Entry, error) {
	prefix := top.Path + "/"
	if top.Path == "" {
		prefix = ""
	}
	sub, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{})
	if err != nil {
		return nil, err
	}
	return append([]catalog.Entry{top}, sub...), nil
}

// Delete removes a file or a folder subtree from the catalog (retracting what
// was derived from blobs nothing else uses). The bytes stay in the blob store:
// the journal still points at them. Sealed content is refused, and so is an
// open folder that contains sealed content.
func (w *Workspace) Delete(ctx context.Context, p string) (int, error) {
	p, err := cleanBelowRoot(p, "delete")
	if err != nil {
		return 0, err
	}
	n := 0
	err = w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		top, err := tx.GetEntry(w.RootID, p)
		if err != nil {
			return fmt.Errorf("delete %q: %w", p, err)
		}
		if err := seal.CheckSubtree(tx, w.RootID, p, "delete"); err != nil {
			return err
		}
		all := []catalog.Entry{top}
		if top.Kind == catalog.KindFolder {
			sub, err := subtree(tx, w.RootID, top)
			if err != nil {
				return err
			}
			all = sub
		}
		for _, e := range all {
			if e.Kind == catalog.KindFile {
				refs, err := adjustRefs(tx, w.RootID, e.Blob, e.Size, -1)
				if err != nil {
					return err
				}
				if refs == 0 {
					if _, err := tx.DeleteLinksBySrc(w.RootID, e.Blob, "supersedes"); err != nil {
						return err
					}
				}
				n++
			}
			if err := tx.DeleteEntry(w.RootID, e.Path); err != nil {
				return err
			}
		}
		payload, _ := json.Marshal(map[string]int{"files": n})
		_, err = tx.AppendEvent(catalog.Event{Root: w.RootID, Actor: w.Actor, Op: "delete", Path: p, Blob: "", PrevBlob: top.Blob, Payload: string(payload)})
		return err
	})
	return n, err
}
