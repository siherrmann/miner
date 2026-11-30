package db

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/model"
)

// thinIndex is the lightweight index kept entirely in memory. It maps node
// names and variables to byte offsets in the .mmap.data file, plus the edges
// and the file list (both small enough to always live in RAM). It is the
// Meta type for the code graph's indexer (see indexer.go).
type thinIndex struct {
	NodeOffsets map[string][]int64 // one name can map to several nodes -- see DB.Nodes
	VarOffsets  map[string][]int64
	Edges       []*model.Edge             // Edges are lightweight enough to keep fully in RAM
	Imports     map[string][]model.Import // keyed by FilePath -- also small enough to keep fully in RAM, see DB.Imports
	Files       []string                  // Track all unique files for fast searching

	// FileRefs says where each file's nodes sit in the data file, so a changed
	// file can be dropped from the index without decoding anything (delta.go).
	FileRefs map[string][]nodeRef
}

// SaveIndex serializes the heavy graph into the data file and the
// lightweight offsets into the sidecar of the layout's index, via the generic
// indexer: the data file is built under a new name in the cache, pushed to the
// store and only then published by the sidecar, so a crash mid-rebuild can't
// corrupt the previous good index.
//
// It always hydrates the full graph into db.Nodes/db.VarIndex first. Without
// this, a save taken after a mutation that never needed to touch other
// files' nodes (CreateFile, CopyFile) would iterate a db.Nodes map
// containing only the handful of nodes some earlier lookup happened to
// hydrate, silently dropping every other previously-indexed file from the
// rebuilt index.
func (db *DB) SaveIndex(ctx context.Context) error {
	db.hydrateAllNodes()

	ix, err := indexerOf(db.Layout)
	if err != nil {
		return err
	}
	if err := ix.Create(); err != nil {
		return err
	}

	// Collect unique files
	uniqueFiles := make(map[string]bool)
	for _, nodes := range db.nodes {
		for _, node := range nodes {
			if node.FilePath != "" {
				uniqueFiles[node.FilePath] = true
			}
		}
	}
	var fileList []string
	for p := range uniqueFiles {
		fileList = append(fileList, p)
	}

	index := thinIndex{
		NodeOffsets: make(map[string][]int64),
		VarOffsets:  make(map[string][]int64),
		Edges:       db.edges,
		Imports:     db.imports,
		Files:       fileList,
		FileRefs:    make(map[string][]nodeRef),
	}

	// Write all Nodes to the data file
	for name, nodes := range db.nodes {
		var offsets []int64
		for _, node := range nodes {
			off, err := ix.Append(*node)
			if err != nil {
				return fmt.Errorf("failed to write node %s: %w", name, err)
			}
			index.FileRefs[node.FilePath] = append(index.FileRefs[node.FilePath], nodeRef{Name: name, Off: off})
			offsets = append(offsets, off)
		}
		index.NodeOffsets[name] = offsets
	}

	// Write all Variable Nodes to the data file
	for varName, nodes := range db.varIndex {
		var offsets []int64
		for _, node := range nodes {
			off, err := ix.Append(*node)
			if err != nil {
				return fmt.Errorf("failed to write variable %s: %w", varName, err)
			}
			index.FileRefs[node.FilePath] = append(index.FileRefs[node.FilePath], nodeRef{Name: varName, Off: off, Var: true})
			offsets = append(offsets, off)
		}
		index.VarOffsets[varName] = offsets
	}

	ix.Meta = index
	if err := ix.SaveMeta(ctx); err != nil {
		return err
	}

	if db.indexer != nil {
		_ = db.indexer.Close() // the old mapping: nothing is written through it
	}
	db.index = &index
	db.indexer = ix
	// A new base replaces every delta; what was in it is part of the graph just written.
	if err := db.removeDelta(ctx); err != nil {
		return err
	}
	db.deltaFiles = nil
	db.fileNames = nil
	return db.SaveDescriptors(ctx)
}

// LoadIndex loads the thin index of the layout into RAM and maps the data
// file using zero-copy mmap, via the generic indexer: the data file is pulled
// into the cache first when the store's copy changed (another writer saved
// meanwhile). A layout without an index wraps store.ErrNotFound.
func (db *DB) LoadIndex(ctx context.Context) error {
	ix, err := indexerOf(db.Layout)
	if err != nil {
		return err
	}
	if err := ix.Load(ctx); err != nil {
		return err
	}
	if db.indexer != nil {
		_ = db.indexer.Close() // the mapping of the index this one replaces
	}

	if ix.Meta.FileRefs == nil {
		if len(ix.Meta.NodeOffsets) > 0 {
			return fmt.Errorf("index has no per-file references; rebuild it with 'index --rehash'")
		}
		ix.Meta.FileRefs = map[string][]nodeRef{}
	}
	db.index = &ix.Meta
	db.indexer = ix
	db.deltaFiles, db.fileNames = nil, nil
	db.nodes = make(map[string][]*model.Node)
	db.varIndex = make(map[string][]*model.Node)
	db.edges = ix.Meta.Edges
	db.imports = ix.Meta.Imports
	if db.imports == nil {
		// gob decodes an empty map as nil; later writes (db.Imports[path] = ...) need one.
		db.imports = make(map[string][]model.Import)
	}

	return db.applyDelta(ctx)
}
