package db

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/system"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/cache"
)

// indexEnvelope is the stored shape of <name>.gob.index: the caller's own
// Meta plus the name of the data file it describes.
type indexEnvelope[Meta any] struct {
	// DataName is the file name (next to the sidecar) of the data file this
	// envelope describes. A rebuild writes a NEW file under a fresh name and
	// publishes it by replacing only this small sidecar, so the big data file
	// is never replaced while another process may hold it open or mapped.
	DataName string
	Meta     Meta
}

// indexer is a generic mmap-backed, length-prefixed gob blob store with a
// small sidecar index kept fully in memory: a <name>.mmap.data.<gen> blob file
// plus a <name>.gob.index offset map (the code graph index), both files of the
// store folder dir. The data file is memory mapped, so it runs on its copy in
// the local cache c (store/cache): Load pulls it when the store's copy
// changed, SaveMeta pushes it. The sidecar is small and read and written
// directly in the store.
//
// It has one write mode, Create: start a fresh data file for a from-scratch
// rebuild. Writes go to a NEW, uniquely named data file that nothing refers to
// until SaveMeta publishes it by rewriting the sidecar (after the data file is
// in the store), so a crash mid-rebuild can't corrupt the previous good
// index, and no file that another process holds open or mapped is ever
// replaced. Small changes on top of a published index are not appended to the
// data file but kept in a delta file (see delta.go).
type indexer[Meta any, Record any] struct {
	st   store.Store
	c    *cache.Cache
	dir  string // the store folder of the files
	name string // the file name prefix, "index"

	dataName string // current data file's name
	creating bool   // dataFile is a rebuild SaveMeta has not published yet

	dataFile *os.File // open for writing while building; nil once finalized
	offset   int64    // write cursor
	mmapData []byte   // zero-copy read view, set by Load

	Meta Meta // caller-owned metadata: offsets, file lists, ...
}

// newIndexer creates an indexer of the files <name>.* in the store folder dir
// of st, whose data files run in the cache c of that folder.
func newIndexer[Meta any, Record any](st store.Store, c *cache.Cache, dir, name string) *indexer[Meta, Record] {
	return &indexer[Meta, Record]{st: st, c: c, dir: dir, name: name}
}

// indexerOf is the indexer of the symbol index of layout.
func indexerOf(layout Layout) (*indexer[thinIndex, model.Node], error) {
	if err := layout.check(); err != nil {
		return nil, err
	}
	c, err := layout.cache()
	if err != nil {
		return nil, err
	}
	return newIndexer[thinIndex, model.Node](layout.Store, c, layout.Data(), path.Base(layout.Index())), nil
}

// dataPath is the local copy of the current data file.
func (ix *indexer[Meta, Record]) dataPath() (string, error) { return ix.c.Path(ix.dataName) }

// metaKey is the store path of the sidecar of the index.
func (ix *indexer[Meta, Record]) metaKey() string { return path.Join(ix.dir, ix.name+".gob.index") }

// dataPrefix is the start of the name of every data file of this index.
func (ix *indexer[Meta, Record]) dataPrefix() string { return ix.name + ".mmap.data." }

// newDataName is a fresh data file name: unique per rebuild, so it never
// collides with a file another process still has open.
func (ix *indexer[Meta, Record]) newDataName() string {
	return fmt.Sprintf("%s%x", ix.dataPrefix(), time.Now().UnixNano())
}

// Create opens a fresh data file, under a new name, in the cache for a
// from-scratch rebuild. Nothing refers to it until SaveMeta publishes it.
func (ix *indexer[Meta, Record]) Create() error {
	name := ix.newDataName()
	local, err := ix.c.Path(name)
	if err != nil {
		return err
	}
	// The cache holds the project's index: readable by the user only.
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		return fmt.Errorf("failed to create the cache folder: %w", err)
	}
	f, err := os.Create(local)
	if err != nil {
		return fmt.Errorf("failed to create mmap data file: %w", err)
	}
	ix.dataFile = f
	ix.dataName = name
	ix.creating = true
	ix.offset = 0
	return nil
}

// removeStaleData deletes every data file of this index except the current
// one, from the store and the cache: the previous generation and any left by
// a rebuild that never published. Best effort -- a file another process still
// maps cannot be deleted on Windows, and is simply tried again after the next
// rebuild.
func (ix *indexer[Meta, Record]) removeStaleData(ctx context.Context) {
	entries, err := ix.st.List(ctx, ix.dir, false)
	if err != nil {
		return
	}
	for _, e := range entries {
		if n := e.Name(); !e.Dir && n != ix.dataName && strings.HasPrefix(n, ix.dataPrefix()) {
			_ = ix.c.Remove(ctx, n)
		}
	}
	local, err := os.ReadDir(ix.c.Dir())
	if err != nil {
		return
	}
	for _, e := range local {
		if n := e.Name(); n != ix.dataName && strings.HasPrefix(n, ix.dataPrefix()) && !strings.Contains(n[len(ix.dataPrefix()):], ".") {
			_ = ix.c.Remove(ctx, n)
		}
	}
}

// Append gob-encodes record, length-prefixes it, and writes it to the end of
// the data file being built. Returns its byte offset for the caller to store in
// Meta. Nothing is durable until SaveMeta has synced the file and published it,
// so there is no per-record fsync (one per node cost 23 ms each on a USB disk).
func (ix *indexer[Meta, Record]) Append(record Record) (int64, error) {
	if ix.dataFile == nil {
		return 0, fmt.Errorf("indexer not open for writing (call Create first)")
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(record); err != nil {
		return 0, fmt.Errorf("failed to encode record: %w", err)
	}
	lenBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(lenBuf, uint32(buf.Len()))

	startOffset := ix.offset
	if _, err := ix.dataFile.Write(lenBuf); err != nil {
		return 0, err
	}
	if _, err := ix.dataFile.Write(buf.Bytes()); err != nil {
		return 0, err
	}
	ix.offset += 4 + int64(buf.Len())
	return startOffset, nil
}

// SaveMeta syncs and closes the new data file, pushes it to the store,
// publishes it by writing the sidecar that names it, deletes the superseded
// data files and stops tracking the file -- that indexer instance is done
// writing.
func (ix *indexer[Meta, Record]) SaveMeta(ctx context.Context) error {
	if ix.dataFile == nil {
		return fmt.Errorf("indexer has nothing to publish (call Create first)")
	}
	if err := ix.dataFile.Sync(); err != nil {
		return fmt.Errorf("failed to fsync data file: %w", err)
	}
	if err := ix.dataFile.Close(); err != nil {
		return fmt.Errorf("failed to close data file: %w", err)
	}
	ix.dataFile, ix.creating = nil, false
	if err := ix.c.Push(ctx, ix.dataName); err != nil {
		return err
	}

	var buf bytes.Buffer
	env := indexEnvelope[Meta]{DataName: ix.dataName, Meta: ix.Meta}
	if err := gob.NewEncoder(&buf).Encode(env); err != nil {
		return fmt.Errorf("failed to encode index meta: %w", err)
	}
	if err := ix.st.Write(ctx, ix.metaKey(), buf.Bytes()); err != nil {
		return fmt.Errorf("failed to write index meta: %w", err)
	}
	ix.removeStaleData(ctx)
	return nil
}

// Load decodes the sidecar meta file into Meta, pulls the data file it names
// into the cache and mmaps it read-only for zero-copy Decode calls. A missing
// meta or data file wraps store.ErrNotFound.
func (ix *indexer[Meta, Record]) Load(ctx context.Context) error {
	content, err := ix.st.Read(ctx, ix.metaKey())
	if err != nil {
		return fmt.Errorf("failed to open gob index: %w", err)
	}
	var env indexEnvelope[Meta]
	if err := gob.NewDecoder(bytes.NewReader(content)).Decode(&env); err != nil {
		return fmt.Errorf("failed to decode thin index: %w", err)
	}
	if env.DataName == "" || env.DataName != path.Base(env.DataName) || !strings.HasPrefix(env.DataName, ix.dataPrefix()) {
		return fmt.Errorf("index sidecar %s names no data file of its own (run 'index' again)", ix.metaKey())
	}
	ix.Meta = env.Meta
	ix.dataName = env.DataName

	ok, err := ix.c.Pull(ctx, ix.dataName)
	if err != nil {
		return fmt.Errorf("failed to fetch mmap data file: %w", err)
	}
	if !ok {
		return fmt.Errorf("failed to open mmap data file %s: %w", ix.dataName, store.ErrNotFound)
	}
	local, err := ix.dataPath()
	if err != nil {
		return err
	}
	dataFile, err := os.Open(local)
	if err != nil {
		return fmt.Errorf("failed to open mmap data file: %w", err)
	}
	defer dataFile.Close()

	info, err := dataFile.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 {
		mmapData, mErr := system.Sys.MmapReadOnly(dataFile, int(info.Size()))
		if mErr != nil {
			return fmt.Errorf("failed to mmap data file: %w", mErr)
		}
		ix.mmapData = mmapData
	}
	return nil
}

// Decode reads and gob-decodes the record at offset. It prefers the mmap
// snapshot taken at Load time (zero-copy); an indexer that just published a
// rebuild has no mapping and reads the data file directly.
func (ix *indexer[Meta, Record]) Decode(offset int64) (Record, error) {
	if ix.mmapData != nil && offset >= 0 && offset+4 <= int64(len(ix.mmapData)) {
		length := int64(binary.LittleEndian.Uint32(ix.mmapData[offset : offset+4]))
		if length >= 0 && offset+4+length <= int64(len(ix.mmapData)) {
			return decodeGob[Record](ix.mmapData[offset+4 : offset+4+length])
		}
	}
	return ix.decodeFromDisk(offset)
}

// decodeFromDisk decodes the record at offset by reading the data file, for
// when it is not mapped.
func (ix *indexer[Meta, Record]) decodeFromDisk(offset int64) (Record, error) {
	var zero Record
	local, err := ix.dataPath()
	if err != nil {
		return zero, err
	}
	f, err := os.Open(local)
	if err != nil {
		return zero, fmt.Errorf("failed to open data file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return zero, fmt.Errorf("failed to stat data file: %w", err)
	}
	lenBuf := make([]byte, 4)
	if _, err := f.ReadAt(lenBuf, offset); err != nil {
		return zero, fmt.Errorf("offset out of bounds: %w", err)
	}
	// The length prefix is read from disk: it is checked against the file
	// before it sizes an allocation.
	length := int64(binary.LittleEndian.Uint32(lenBuf))
	if offset+4+length > info.Size() {
		return zero, fmt.Errorf("offset out of bounds: the record at %d runs past the end of the data file", offset)
	}
	recordBytes := make([]byte, length)
	if _, err := f.ReadAt(recordBytes, offset+4); err != nil {
		return zero, fmt.Errorf("offset out of bounds: %w", err)
	}
	return decodeGob[Record](recordBytes)
}

// decodeGob decodes one gob encoded record.
func decodeGob[Record any](data []byte) (Record, error) {
	var record Record
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&record); err != nil {
		var zero Record
		return zero, err
	}
	return record, nil
}

// Close releases whatever Create/Load left open: the write-mode dataFile
// handle, if one is open, and the read-only mmap Load took over the data
// file, if any. Short-lived CLI processes may skip it (the OS reclaims the
// mapping at exit), but a caller that opens many Indexers/DBs across the life of
// one long-running process must call it, or it leaks one mapped region per Load.
func (ix *indexer[Meta, Record]) Close() error {
	var closeErr error
	if ix.dataFile != nil {
		closeErr = ix.dataFile.Close()
		ix.dataFile = nil
	}
	if ix.mmapData != nil {
		if err := system.Sys.Munmap(ix.mmapData); err != nil && closeErr == nil {
			closeErr = err
		}
		ix.mmapData = nil
	}
	return closeErr
}
