// scanFolder reconciles a folder of the project store with the catalog the way git's index
// does: size and the store's Version first, bytes are only hashed when those changed, the hash
// is compared with the one the catalog holds, and only real differences are
// applied. Moving or renaming a file with the same bytes costs one row change;
// everything derived from the bytes is shared.

package index

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"time"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/store"
)

// walkFunc enumerates the candidate files of a scan: rel is the slash separated
// path relative to the scanned folder, e its entry in the store. The walker
// applies the ignore rules (.gitignore, .minerignore, default skip lists); the
// scan itself decides nothing about them.
type walkFunc func(fn func(rel string, e store.Entry) error) error

// scanOptions configures Scan.
type scanOptions struct {
	Root  string      // catalog root id
	Store store.Store // the project's files
	Dir   string      // store path of the folder the relative paths resolve against
	Walk  walkFunc
	// Blobs, when set, receives the bytes of every added or changed file (the
	// knowledge pipeline keeps its own copy). When nil only hashes are kept
	// (a code repo: the working tree is the source of the bytes).
	Blobs *blob.Store
	// Accept, when set, filters the walked files (e.g. only extensions that
	// have a grammar for the code pipeline).
	Accept func(rel string) bool
	// CopyBlob, when set, decides per file whether its bytes are copied into
	// Blobs (default: all files when Blobs is set).
	CopyBlob func(rel string) bool
	// OwnPipeline, when set, gives a new file a pipeline of its own ("" keeps
	// what its folder says). A document in a code folder is read as knowledge
	// this way: the pipeline is per folder by default, but the catalog holds
	// it per entry.
	OwnPipeline func(rel string) string
	// DefaultPipeline is used for files whose folders set no pipeline.
	DefaultPipeline string
	Actor           string
	Force           bool // rehash every file regardless of size/version
	NoJournal       bool // do not append events
	// JournalPath, when set, decides per path whether its events are journaled
	// (code edits are journaled by the miner's own mutations, so the code
	// pipeline does not).
	JournalPath func(rel string) bool
}

// Change is one applied difference.
type Change struct {
	Kind     string // add, modify, delete, move
	Path     string
	From     string // move: old path
	Blob     string
	PrevBlob string
}

// Violation is a change on disk that was NOT applied because the path is sealed.
type Violation struct {
	Path   string
	Detail string
}

// ScanResult summarizes a scan.
type ScanResult struct {
	Changes    []Change
	Violations []Violation
	Walked     int // files the walker produced
	Statted    int // files whose size/version matched the catalog (no read)
	Hashed     int // files read and hashed
	Unchanged  int
	Duration   time.Duration
}

// Count returns how many changes have kind.
func (r ScanResult) Count(kind string) int {
	n := 0
	for _, c := range r.Changes {
		if c.Kind == kind {
			n++
		}
	}
	return n
}

// seen is one walked file and what the walk found out about it against its catalog row.
type seen struct {
	rel     string
	size    int64
	version string
	hash    string
	isNew   bool          // no catalog row yet
	isMod   bool          // other bytes than the catalog row
	prev    catalog.Entry // the catalog row, when there is one
	copied  bool          // bytes were copied into the blob store
	touch   bool          // same bytes, only size or version changed
}

// scanFolder walks the folder and applies the differences to the catalog in one
// transaction.
func scanFolder(ctx context.Context, cat *catalog.Catalog, o scanOptions) (ScanResult, error) {
	start := time.Now()
	var res ScanResult

	// 1. Current rows.
	existing := map[string]catalog.Entry{}
	if err := cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(o.Root, "", catalog.EntryFilter{Kind: catalog.KindFile})
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.Attrs[catalog.AttrOrigin] == catalog.OriginIngest {
				continue // handed in by core/ingest: it is not on the disk and is not the scan's to delete
			}
			existing[e.Path] = e
		}
		return nil
	}); err != nil {
		return res, fmt.Errorf("scan: %w", err)
	}

	// 2. Walk the disk, hashing only what changed.
	disk := map[string]*seen{}
	err := o.Walk(func(rel string, e store.Entry) error {
		if o.Accept != nil && !o.Accept(rel) {
			return nil
		}
		res.Walked++
		s := &seen{rel: rel, size: e.Size, version: e.Version}
		prev, had := existing[rel]
		if had && !o.Force && prev.Size == s.size && prev.Version == s.version {
			res.Statted++
			s.prev, s.hash = prev, prev.Blob
			disk[rel] = s
			return nil
		}
		data, err := o.Store.Read(ctx, path.Join(o.Dir, rel))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil // vanished while walking: treated as absent
			}
			return err
		}
		res.Hashed++
		if o.Blobs != nil && (o.CopyBlob == nil || o.CopyBlob(rel)) {
			if s.hash, err = o.Blobs.Put(ctx, data); err != nil {
				return err
			}
			s.copied = true
		} else {
			s.hash = blob.Sum(data)
		}
		s.size = int64(len(data))
		switch {
		case !had:
			s.isNew = true
		case prev.Blob != s.hash:
			s.isMod, s.prev = true, prev
		default:
			s.touch, s.prev = true, prev // same bytes, new version
		}
		disk[rel] = s
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("scan: walk %s: %w", o.Dir, err)
	}

	// 3. Classify.
	var added, modified, touched []*seen
	for _, s := range disk {
		switch {
		case s.isNew:
			added = append(added, s)
		case s.isMod:
			modified = append(modified, s)
		case s.touch:
			touched = append(touched, s)
		}
	}
	var deleted []catalog.Entry
	for p, e := range existing {
		if _, ok := disk[p]; !ok {
			deleted = append(deleted, e)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].rel < added[j].rel })
	sort.Slice(modified, func(i, j int) bool { return modified[i].rel < modified[j].rel })
	sort.Slice(deleted, func(i, j int) bool { return deleted[i].Path < deleted[j].Path })

	// Moves: an added file whose hash equals a deleted file's hash.
	byHash := map[string][]int{}
	for i, d := range deleted {
		byHash[d.Blob] = append(byHash[d.Blob], i)
	}
	moved := map[int]string{} // deleted index -> new path
	var trulyAdded []*seen
	for _, a := range added {
		if idx := byHash[a.hash]; len(idx) > 0 {
			moved[idx[0]] = a.rel
			byHash[a.hash] = idx[1:]
			continue
		}
		trulyAdded = append(trulyAdded, a)
	}

	// 4. Apply in one transaction.
	err = cat.Tx(ctx, func(tx *catalog.Tx) error {
		if _, err := seal.EnsureRoot(tx, o.Root, "", ""); err != nil {
			return err
		}
		ev := func(op, p, dest, blobH, prev string, copied bool) error {
			if o.NoJournal || (o.JournalPath != nil && !o.JournalPath(p)) {
				return nil
			}
			payload := ""
			if !copied {
				payload = "store=tree" // hashes only: the bytes live in the working tree
			}
			_, err := tx.AppendEvent(catalog.Event{Root: o.Root, Actor: o.Actor, Op: op, Path: p, Dest: dest, Blob: blobH, PrevBlob: prev, Payload: payload})
			return err
		}
		violate := func(p, detail string) { res.Violations = append(res.Violations, Violation{p, detail}) }
		guard := func(p string) bool { // true = may change
			if err := seal.CheckWrite(tx, o.Root, p, "apply scan change to"); err != nil {
				violate(p, err.Error())
				return false
			}
			return true
		}
		unref := func(hash string) error {
			b, err := tx.GetBlob(o.Root, hash)
			if err != nil {
				if errors.Is(err, catalog.ErrNotFound) {
					return nil
				}
				return err
			}
			if b.Refs--; b.Refs < 0 {
				b.Refs = 0
			}
			if b.Refs == 0 {
				if _, err := tx.DeleteLinksBySrc(o.Root, hash, "supersedes"); err != nil {
					return err
				}
			}
			return tx.PutBlob(b)
		}
		ref := func(hash string, size int64) error {
			b, err := tx.GetBlob(o.Root, hash)
			if errors.Is(err, catalog.ErrNotFound) {
				b = catalog.BlobRow{Root: o.Root, Hash: hash, Size: size}
			} else if err != nil {
				return err
			}
			b.Refs++
			return tx.PutBlob(b)
		}
		newEntry := func(s *seen) (catalog.Entry, bool, error) {
			e := catalog.Entry{Root: o.Root, Path: s.rel, Kind: catalog.KindFile, Blob: s.hash, Size: s.size, Version: s.version}
			if !s.copied {
				e.Attrs = map[string]string{"store": "tree"} // the bytes live in the working tree
			}
			if err := seal.EnsureFolders(tx, o.Root, catalog.Parent(s.rel)); err != nil {
				return e, false, err
			}
			if o.OwnPipeline != nil {
				e.Pipeline = o.OwnPipeline(s.rel)
			}
			if err := seal.Inherit(tx, &e); err != nil {
				return e, false, err
			}
			if e.PipelineEff == "" {
				e.PipelineEff = o.DefaultPipeline
			}
			return e, e.PipelineEff != catalog.PipelineNone, nil
		}

		for _, s := range touched {
			e := s.prev
			e.Size, e.Version = s.size, s.version
			if err := tx.UpdateEntry(e); err != nil {
				return err
			}
			res.Unchanged++
		}
		for _, s := range trulyAdded {
			if !guard(s.rel) {
				continue
			}
			e, ok, err := newEntry(s)
			if err != nil {
				return err
			}
			if !ok {
				continue // pipeline none
			}
			if err := tx.PutEntry(e); err != nil {
				return err
			}
			if err := ref(s.hash, s.size); err != nil {
				return err
			}
			if err := ev("add", s.rel, "", s.hash, "", s.copied); err != nil {
				return err
			}
			res.Changes = append(res.Changes, Change{Kind: "add", Path: s.rel, Blob: s.hash})
		}
		for _, s := range modified {
			if !guard(s.rel) {
				continue
			}
			e := s.prev
			e.Blob, e.Size, e.Version = s.hash, s.size, s.version
			if !s.copied {
				if e.Attrs == nil {
					e.Attrs = map[string]string{}
				}
				e.Attrs["store"] = "tree"
			} else {
				delete(e.Attrs, "store")
			}
			if err := tx.UpdateEntry(e); err != nil {
				return err
			}
			if err := ref(s.hash, s.size); err != nil {
				return err
			}
			if err := unref(s.prev.Blob); err != nil {
				return err
			}
			if err := tx.ReplaceLinks(o.Root, "supersedes", s.hash, []catalog.Link{{Dst: s.prev.Blob, DstKind: "blob", Qualifier: s.rel, Resolved: true}}); err != nil {
				return err
			}
			if err := ev("update", s.rel, "", s.hash, s.prev.Blob, s.copied); err != nil {
				return err
			}
			res.Changes = append(res.Changes, Change{Kind: "modify", Path: s.rel, Blob: s.hash, PrevBlob: s.prev.Blob})
		}
		for i, d := range deleted {
			if to, isMove := moved[i]; isMove {
				if !guard(d.Path) || !guard(to) {
					continue
				}
				if err := tx.DeleteEntry(o.Root, d.Path); err != nil {
					return err
				}
				s := disk[to]
				e, ok, err := newEntry(s)
				if err != nil {
					return err
				}
				if !ok {
					// moved into a pipeline-none folder: treat as a delete
					if err := unref(d.Blob); err != nil {
						return err
					}
					continue
				}
				e.Attrs = d.Attrs
				if err := tx.PutEntry(e); err != nil {
					return err
				}
				if err := ev("move", d.Path, to, d.Blob, d.Blob, d.Attrs["store"] != "tree"); err != nil {
					return err
				}
				res.Changes = append(res.Changes, Change{Kind: "move", Path: to, From: d.Path, Blob: d.Blob, PrevBlob: d.Blob})
				continue
			}
			if !guard(d.Path) {
				continue
			}
			if err := tx.DeleteEntry(o.Root, d.Path); err != nil {
				return err
			}
			if err := unref(d.Blob); err != nil {
				return err
			}
			if err := ev("delete", d.Path, "", "", d.Blob, d.Attrs["store"] != "tree"); err != nil {
				return err
			}
			res.Changes = append(res.Changes, Change{Kind: "delete", Path: d.Path, PrevBlob: d.Blob})
		}
		res.Unchanged += res.Statted
		return nil
	})
	res.Duration = time.Since(start)
	if err != nil {
		return res, fmt.Errorf("scan: %w", err)
	}
	return res, nil
}
