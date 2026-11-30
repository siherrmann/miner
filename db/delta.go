package db

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// The delta file.
//
// Rewriting the whole symbol index to change one file costs far more than
// parsing that file (on gpuer/coder: ~310 ms of 540 ms was SaveIndex, and the
// purge hydrated every node). So a published index (index.gob.index +
// index.mmap.data.<gen>) is left alone and the files that changed since are
// kept in index.delta:
//
//   - the replacement nodes of every changed file (or "deleted"),
//   - the complete edge list and import table after those changes (both are
//     small and always in RAM anyway),
//   - the name of the base data file it applies to.
//
// The delta is a small file of the store, read and written directly (it is not
// memory mapped, so it needs no cache). LoadIndex applies the delta: the base offsets of each changed file (recorded
// in thinIndex.FileRefs when the base was written) are dropped from the name
// lists, and the replacement nodes are put into the in-memory caches. Nothing
// else is decoded. The delta is written with one atomic store.Write, exactly
// like the sidecar, so a crash leaves either the old or the new delta; a delta whose Base is not the current data file is
// stale and ignored. When more than deltaMaxFiles files are in it, or a plain
// SaveIndex runs (every miner mutation does), everything is compacted into a new
// base and the delta file is removed.

// deltaMaxFiles is the number of changed files after which the delta is
// compacted into a new base.
const deltaMaxFiles = 64

// ErrDeltaFull asks the caller to compact with SaveIndex.
var ErrDeltaFull = errors.New("delta is full: compact with SaveIndex")

// nodeRef is where one node of a file sits in the base data file.
type nodeRef struct {
	Name string
	Off  int64
	Var  bool
}

// fileDelta is the state of one changed file in the delta.
type fileDelta struct {
	Deleted bool
	Nodes   []*model.Node // top-level nodes of the file, FilePath set; variables are their children
}

// indexDelta is the content of the delta file.
type indexDelta struct {
	Base    string // data file name of the base this applies to
	Files   map[string]fileDelta
	Edges   []*model.Edge
	Imports map[string][]model.Import
}

// deltaPath is the store path of the delta file of the layout's index.
func deltaPath(l Layout) string { return l.Index() + ".delta" }

// maskFile removes the base offsets of path from the name lists and hydrates
// the names path defines, so a purge can work on just those names. ok is false
// when the loaded index has no per-file references (a freshly parsed DB), in
// which case the caller purges the whole graph.
func (db *DB) maskFile(path string) (names []string, ok bool) {
	if db.index == nil || db.index.FileRefs == nil {
		return nil, false
	}
	names = db.unlinkFile(path)
	for _, n := range names {
		db.nodesNamed(n) // the rest of the name, from the base, into the cache
	}
	return names, true
}

// unlinkFile drops the base offsets of path from the name lists (nothing is
// decoded) and returns the node names the file defines.
func (db *DB) unlinkFile(path string) (names []string) {
	set := map[string]bool{}
	for n := range db.fileNames[path] {
		set[n] = true
	}
	for _, r := range db.index.FileRefs[path] {
		offs := db.index.NodeOffsets
		if r.Var {
			offs = db.index.VarOffsets
		} else {
			set[r.Name] = true
		}
		kept := offs[r.Name][:0:0]
		for _, o := range offs[r.Name] {
			if o != r.Off {
				kept = append(kept, o)
			}
		}
		if len(kept) == 0 {
			delete(offs, r.Name)
		} else {
			offs[r.Name] = kept
		}
	}
	delete(db.index.FileRefs, path)
	for n := range set {
		names = append(names, n)
	}
	return names
}

// noteNames remembers which names a freshly parsed file defines, so a later
// purge in the same run finds them without a base reference.
func (db *DB) noteNames(path string, nodes []*model.Node) {
	if db.fileNames == nil {
		db.fileNames = map[string]map[string]bool{}
	}
	m := map[string]bool{}
	for _, n := range nodes {
		m[n.Name] = true
	}
	db.fileNames[path] = m
}

// ensureVar loads the base variables of name into the cache (like
// nodesNamed does for nodes), so appending a new one does not hide them.
func (db *DB) ensureVar(name string) {
	if _, ok := db.varIndex[name]; ok || db.index == nil {
		return
	}
	if offs, ok := db.index.VarOffsets[name]; ok {
		vars := make([]*model.Node, 0, len(offs))
		for _, off := range offs {
			if n, err := db.decodeNodeFromMmap(off); err == nil {
				vars = append(vars, n)
			}
		}
		db.varIndex[name] = vars
	}
}

// applyDelta reads the delta file (if there is one for the loaded base) and
// folds it into the in-memory graph.
func (db *DB) applyDelta(ctx context.Context) error {
	raw, err := db.Layout.Store.Read(ctx, deltaPath(db.Layout))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read index delta: %w", err)
	}
	var d indexDelta
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&d); err != nil {
		return fmt.Errorf("failed to decode index delta: %w", err)
	}
	if d.Base != db.indexer.dataName {
		return nil // belongs to a base that has since been replaced
	}
	db.deltaFiles = d.Files
	db.edges = d.Edges
	db.imports = d.Imports
	if db.imports == nil {
		db.imports = make(map[string][]model.Import)
	}
	for path := range d.Files { // first unlink all, so no hydration sees a stale base node
		db.unlinkFile(path)
	}
	for path, fd := range d.Files {
		if fd.Deleted {
			continue
		}
		db.noteNames(path, fd.Nodes)
		for _, n := range fd.Nodes {
			db.nodesNamed(n.Name)
			db.nodes[n.Name] = append(db.nodes[n.Name], n)
			for _, c := range n.Children {
				if c.Type == "variable" {
					db.ensureVar(c.Name)
					db.varIndex[c.Name] = append(db.varIndex[c.Name], c)
				}
			}
		}
	}
	db.refreshFiles(d.Files)
	return nil
}

// refreshFiles brings Index.Files in line with the changed files.
func (db *DB) refreshFiles(changed map[string]fileDelta) {
	if db.index == nil || len(changed) == 0 {
		return
	}
	set := map[string]bool{}
	for _, f := range db.index.Files {
		set[f] = true
	}
	for path, fd := range changed {
		if fd.Deleted || len(fd.Nodes) == 0 {
			delete(set, path)
		} else {
			set[path] = true
		}
	}
	db.index.Files = db.index.Files[:0:0]
	for f := range set {
		db.index.Files = append(db.index.Files, f)
	}
}

// ApplyFileChange brings the in-memory graph in line with path in the store without
// touching the rest of the index: the file's old nodes are purged by name, and
// if the file exists and has a grammar it is parsed again. The change is
// recorded for SaveDelta.
func (db *DB) ApplyFileChange(ctx context.Context, path string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if db.index == nil || db.index.FileRefs == nil {
		return fmt.Errorf("the loaded index has no per-file references; rebuild it with 'index --rehash'")
	}
	if db.deltaFiles == nil {
		db.deltaFiles = map[string]fileDelta{}
	}
	db.cleaner.PurgeFile(db, path)
	delete(db.fileNames, path)
	if e, err := db.Layout.Store.Stat(ctx, path); err != nil || e.Dir || !db.Supports(path) {
		db.deltaFiles[path] = fileDelta{Deleted: true}
		db.refreshFiles(map[string]fileDelta{path: {Deleted: true}})
		return nil
	}
	if err := db.parseFile(ctx, path); err != nil {
		return err
	}
	fd := fileDelta{Nodes: db.takeParsed(path)}
	db.deltaFiles[path] = fd
	db.refreshFiles(map[string]fileDelta{path: fd})
	return nil
}

// takeParsed returns the top-level nodes the last parse of path produced.
func (db *DB) takeParsed(path string) []*model.Node {
	var out []*model.Node
	for name := range db.fileNames[path] {
		for _, n := range db.nodes[name] {
			if n.FilePath == path {
				out = append(out, n)
			}
		}
	}
	return out
}

// SaveDelta publishes the accumulated changes next to the loaded base. It
// returns ErrDeltaFull when the delta has outgrown its threshold; the caller
// then runs SaveIndex, which compacts.
func (db *DB) SaveDelta(ctx context.Context) error {
	if db.indexer == nil {
		return fmt.Errorf("no base index loaded")
	}
	if len(db.deltaFiles) > deltaMaxFiles {
		return ErrDeltaFull
	}
	d := indexDelta{Base: db.indexer.dataName, Files: db.deltaFiles, Edges: db.edges, Imports: db.imports}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(d); err != nil {
		return fmt.Errorf("failed to encode index delta: %w", err)
	}
	if err := db.Layout.Store.Write(ctx, deltaPath(db.Layout), buf.Bytes()); err != nil {
		return fmt.Errorf("failed to write index delta: %w", err)
	}
	return nil
}

// removeDelta deletes a delta a new base has made obsolete.
func (db *DB) removeDelta(ctx context.Context) error {
	if err := db.Layout.Store.Delete(ctx, deltaPath(db.Layout)); err != nil {
		return fmt.Errorf("failed to remove the index delta: %w", err)
	}
	return nil
}

// ResetGraph forgets the loaded graph (nodes, edges, imports, index, delta), for
// a caller that decided to rebuild from the source tree.
func (db *DB) ResetGraph() {
	if db.indexer != nil {
		_ = db.indexer.Close()
	}
	db.nodes = make(map[string][]*model.Node)
	db.varIndex = make(map[string][]*model.Node)
	db.edges = nil
	db.imports = make(map[string][]model.Import)
	db.index, db.indexer = nil, nil
	db.deltaFiles, db.fileNames = nil, nil
}
