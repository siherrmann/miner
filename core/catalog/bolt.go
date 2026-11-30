package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Catalog is the transactional store of a workspace: ONE bbolt file (B+ tree,
// ACID, one writer, many readers) with one bucket per table, so a transaction is
// atomic across entries, blobs, links and events. Keys are the parts joined by a NUL byte; prefix scans replace
// indexes, and every table is keyed root-first, so the rows of one root (and,
// below it, one path prefix, one link type + source, one event range) are a
// contiguous key range in their own bucket:
//
//	entry root NUL path                         -> Entry
//	blob  root NUL hash                         -> BlobRow
//	link  root NUL typ NUL srcBlob NUL ord(10)  -> Link
//	event root NUL seq(20)                      -> Event
//
// Roots, paths, types and hashes must not contain NUL.
//
// The price of one file: a large link import holds the single
// writer (so import links in transactions of at least 1000 puts with sorted
// keys, see know.Process), and bbolt never returns freed pages to the file system.
type Catalog struct {
	db *bolt.DB
}

// FileName is the catalog file inside the knowledge folder.
const FileName = "catalog.bolt"

var (
	bktEntry   = []byte("entry")
	bktBlob    = []byte("blob")
	bktLink    = []byte("link")
	bktLinkSrc = []byte("linksrc")
	bktEvent   = []byte("event")
)

// bktRow is the bucket of a row table; the table name is the bucket name.
func bktRow(t Table) []byte { return []byte(t) }

// Open opens (creating if needed) the catalog file in dir. Opening waits up
// to timeout (default 5 s) for another process holding the file.
func Open(dir string, timeout time.Duration) (*Catalog, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	// The catalog holds the project's history and texts: readable by the user only.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	path := filepath.Join(dir, FileName)
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: timeout})
	if err != nil {
		return nil, fmt.Errorf("catalog: open %s: %w", path, err)
	}
	if err := ensureBuckets(db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Catalog{db: db}, nil
}

// buckets are the names of every bucket of a catalog.
func buckets() [][]byte {
	out := [][]byte{bktEntry, bktBlob, bktLink, bktLinkSrc, bktEvent}
	for _, t := range tables {
		out = append(out, bktRow(t))
	}
	return out
}

// ensureBuckets creates the buckets a catalog is missing. It writes only when
// one is missing: every bbolt write transaction changes the file, and an
// unchanged catalog file is what spares its upload to the store (knowledge.Workspace).
func ensureBuckets(db *bolt.DB) error {
	missing := false
	if err := db.View(func(tx *bolt.Tx) error {
		for _, bk := range buckets() {
			missing = missing || tx.Bucket(bk) == nil
		}
		return nil
	}); err != nil {
		return fmt.Errorf("catalog: read buckets: %w", err)
	}
	if !missing {
		return nil
	}
	err := db.Update(func(tx *bolt.Tx) error {
		for _, bk := range buckets() {
			if _, err := tx.CreateBucketIfNotExists(bk); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("catalog: create buckets: %w", err)
	}
	return nil
}

// Close closes the catalog file.
func (b *Catalog) Close() error { return b.db.Close() }

// Tx runs fn in one bbolt write transaction, so every table changes or none
// does. Writers are serialized.
func (b *Catalog) Tx(ctx context.Context, fn func(*Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.db.Update(func(tx *bolt.Tx) error { return fn(&Tx{tx: tx, write: true}) })
}

// View runs fn in a read-only snapshot.
func (b *Catalog) View(ctx context.Context, fn func(*Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.db.View(func(tx *bolt.Tx) error { return fn(&Tx{tx: tx}) })
}

// Tx is one transaction of a Catalog, writable (Catalog.Tx) or not (Catalog.View).
type Tx struct {
	tx    *bolt.Tx
	write bool
}

// errReadOnly is the error of a write inside View.
var errReadOnly = errors.New("catalog: write in a read-only transaction")

// wbk returns the bucket name for writing; a read-only transaction refuses.
func (t *Tx) wbk(name []byte) (*bolt.Bucket, error) {
	if !t.write {
		return nil, errReadOnly
	}
	bk := t.tx.Bucket(name)
	// Links and events are written in ascending key order (sorted imports, a
	// growing sequence): fill pages almost full instead of the default of one half,
	// which nearly doubles the file for this pattern.
	if bytes.Equal(name, bktLink) || bytes.Equal(name, bktEvent) {
		bk.FillPercent = 0.9
	}
	return bk, nil
}

// key joins root and parts with NUL bytes.
func key(root string, parts ...string) []byte {
	var buf bytes.Buffer
	buf.WriteString(root)
	for _, p := range parts {
		buf.WriteByte(0)
		buf.WriteString(p)
	}
	return buf.Bytes()
}

// prefixOf is key with a trailing NUL: the prefix of every key below the parts.
func prefixOf(root string, parts ...string) []byte {
	k := key(root, parts...)
	return append(k, 0)
}

// get decodes the JSON value of k; a missing key is ErrNotFound.
func get[T any](bk *bolt.Bucket, k []byte) (T, error) {
	var v T
	raw := bk.Get(k)
	if raw == nil {
		return v, ErrNotFound
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		var zero T
		return zero, fmt.Errorf("catalog: decode %q: %w", k, err)
	}
	return v, nil
}

// put stores v as JSON under k.
func put(bk *bolt.Bucket, k []byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("catalog: encode %q: %w", k, err)
	}
	if err := bk.Put(k, raw); err != nil {
		return fmt.Errorf("catalog: put %q: %w", k, err)
	}
	return nil
}

// scan walks keys with the prefix in order; fn returns (keep, stop).
func scan[T any](bk *bolt.Bucket, prefix []byte, fn func(T) (bool, bool)) ([]T, error) {
	var out []T
	c := bk.Cursor()
	for k, v := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Next() {
		var x T
		if err := json.Unmarshal(v, &x); err != nil {
			return nil, fmt.Errorf("catalog: decode %q: %w", k, err)
		}
		keep, stop := fn(x)
		if keep {
			out = append(out, x)
		}
		if stop {
			break
		}
	}
	return out, nil
}

// contains reports whether x is one of s.
func contains(s []string, x string) bool {
	for _, y := range s {
		if y == x {
			return true
		}
	}
	return false
}

// --- entries ---

// GetEntry returns the entry of path in root, ErrNotFound when there is none.
func (t *Tx) GetEntry(root, path string) (Entry, error) {
	bk := t.tx.Bucket(bktEntry)
	return get[Entry](bk, key(root, path))
}

// InsertEntry stores a new entry; ErrExists if one is present.
func (t *Tx) InsertEntry(e Entry) error {
	bk, err := t.wbk(bktEntry)
	if err != nil {
		return err
	}
	k := key(e.Root, e.Path)
	if bk.Get(k) != nil {
		return fmt.Errorf("%w: entry %q", errExists, e.Path)
	}
	return put(bk, k, e)
}

// UpdateEntry replaces a present entry; ErrNotFound if it is absent.
func (t *Tx) UpdateEntry(e Entry) error {
	bk, err := t.wbk(bktEntry)
	if err != nil {
		return err
	}
	k := key(e.Root, e.Path)
	if bk.Get(k) == nil {
		return fmt.Errorf("%w: entry %q", ErrNotFound, e.Path)
	}
	return put(bk, k, e)
}

// PutEntry stores e, inserting or replacing it.
func (t *Tx) PutEntry(e Entry) error {
	bk, err := t.wbk(bktEntry)
	if err != nil {
		return err
	}
	return put(bk, key(e.Root, e.Path), e)
}

// DeleteEntry removes the entry of path in root; ErrNotFound if it is absent.
func (t *Tx) DeleteEntry(root, path string) error {
	bk, err := t.wbk(bktEntry)
	if err != nil {
		return err
	}
	k := key(root, path)
	if bk.Get(k) == nil {
		return fmt.Errorf("%w: entry %q", ErrNotFound, path)
	}
	return bk.Delete(k)
}

// ScanEntries returns entries whose path starts with prefix (a plain
// string prefix: pass "dir/" for the subtree of dir), in path order.
func (t *Tx) ScanEntries(root, prefix string, f EntryFilter) ([]Entry, error) {
	bk := t.tx.Bucket(bktEntry)
	n := 0
	// The key is root NUL path, so the scan prefix is root NUL prefix.
	return scan(bk, key(root, prefix), func(e Entry) (bool, bool) {
		if !f.match(e) {
			return false, false
		}
		n++
		return true, f.Limit > 0 && n >= f.Limit
	})
}

// --- blobs ---

// GetBlob returns the registry row of hash in root, ErrNotFound when there is none.
func (t *Tx) GetBlob(root, hash string) (BlobRow, error) {
	bk := t.tx.Bucket(bktBlob)
	return get[BlobRow](bk, key(root, hash))
}

// PutBlob stores b, inserting or replacing it.
func (t *Tx) PutBlob(b BlobRow) error {
	bk, err := t.wbk(bktBlob)
	if err != nil {
		return err
	}
	return put(bk, key(b.Root, b.Hash), b)
}

// ScanBlobs returns the registry rows of root that pass f, in hash order.
func (t *Tx) ScanBlobs(root string, f BlobFilter) ([]BlobRow, error) {
	bk := t.tx.Bucket(bktBlob)
	n := 0
	return scan(bk, prefixOf(root), func(b BlobRow) (bool, bool) {
		if !f.match(b) {
			return false, false
		}
		n++
		return true, f.Limit > 0 && n >= f.Limit
	})
}

// --- links ---

// linkKey is the key of link ord of (root, typ, src); the padding keeps the
// links in Ord order.
func linkKey(root, typ, src string, ord int) []byte {
	return key(root, typ, src, fmt.Sprintf("%010d", ord))
}

// ReplaceLinks atomically replaces all links of (root, typ, srcBlob) by
// links (Ord is assigned from the slice position; Root/Typ/SrcBlob are
// forced to the arguments). An empty slice deletes them.
func (t *Tx) ReplaceLinks(root, typ, srcBlob string, links []Link) error {
	bk, err := t.wbk(bktLink)
	if err != nil {
		return err
	}
	idx, err := t.wbk(bktLinkSrc)
	if err != nil {
		return err
	}
	if _, err := deleteRange(bk, prefixOf(root, typ, srcBlob)); err != nil {
		return err
	}
	for i, l := range links {
		l.Root, l.Typ, l.SrcBlob, l.Ord = root, typ, srcBlob, i
		if err := put(bk, linkKey(root, typ, srcBlob, i), l); err != nil {
			return err
		}
	}
	// secondary index: which (src, typ) groups exist, so retracting a source
	// does not scan every link of the root
	ik := key(root, srcBlob, typ)
	if len(links) == 0 {
		return idx.Delete(ik)
	}
	return idx.Put(ik, []byte{1})
}

// deleteRange deletes every key with the prefix and returns how many.
func deleteRange(bk *bolt.Bucket, prefix []byte) (int, error) {
	c := bk.Cursor()
	var del [][]byte
	for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
		del = append(del, append([]byte(nil), k...))
	}
	for _, k := range del {
		if err := bk.Delete(k); err != nil {
			return 0, err
		}
	}
	return len(del), nil
}

// DeleteLinksBySrc retracts every link derived from srcBlob except the types
// listed in except (e.g. "supersedes", which is a record, not a derivation).
func (t *Tx) DeleteLinksBySrc(root, srcBlob string, except ...string) (int, error) {
	bk, err := t.wbk(bktLink)
	if err != nil {
		return 0, err
	}
	idx, err := t.wbk(bktLinkSrc)
	if err != nil {
		return 0, err
	}
	p := prefixOf(root, srcBlob)
	var typs []string
	c := idx.Cursor()
	for k, _ := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, _ = c.Next() {
		if typ := string(k[len(p):]); !contains(except, typ) {
			typs = append(typs, typ)
		}
	}
	total := 0
	for _, typ := range typs {
		n, err := deleteRange(bk, prefixOf(root, typ, srcBlob))
		if err != nil {
			return 0, err
		}
		total += n
		if err := idx.Delete(key(root, srcBlob, typ)); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// ScanLinks returns the links of root that pass f, in (typ, source, ord) order.
func (t *Tx) ScanLinks(root string, f LinkFilter) ([]Link, error) {
	bk := t.tx.Bucket(bktLink)
	p := prefixOf(root)
	if f.Typ != "" {
		p = prefixOf(root, f.Typ)
		if f.SrcBlob != "" {
			p = prefixOf(root, f.Typ, f.SrcBlob)
		}
	}
	n := 0
	return scan(bk, p, func(l Link) (bool, bool) {
		if !f.match(l) {
			return false, false
		}
		n++
		return true, f.Limit > 0 && n >= f.Limit
	})
}

// --- events ---

// eventKey is the key of event seq of root; the padding keeps the events in
// Seq order.
func eventKey(root string, seq int64) []byte {
	return key(root, fmt.Sprintf("%020d", seq))
}

// lastEvent returns the newest event of root, the zero Event for none.
func (t *Tx) lastEvent(root string) (Event, error) {
	bk := t.tx.Bucket(bktEvent)
	c := bk.Cursor()
	// Seek the first key past this root's range (root NUL ... < root 0x01).
	end := append([]byte(root), 1)
	k, v := c.Seek(end)
	if k == nil {
		k, v = c.Last()
	} else {
		k, v = c.Prev()
	}
	if k == nil || !bytes.HasPrefix(k, prefixOf(root)) {
		return Event{}, nil
	}
	var e Event
	if err := json.Unmarshal(v, &e); err != nil {
		return Event{}, fmt.Errorf("catalog: decode %q: %w", k, err)
	}
	return e, nil
}

// AppendEvent assigns Seq, TS (when 0), PrevHash and Hash and stores the
// event; it returns the stored event.
func (t *Tx) AppendEvent(e Event) (Event, error) {
	if !t.write {
		return Event{}, errReadOnly
	}
	prev, err := t.lastEvent(e.Root)
	if err != nil {
		return Event{}, err
	}
	e = chain(e, prev, time.Now().UnixNano())
	bk, err := t.wbk(bktEvent)
	if err != nil {
		return Event{}, err
	}
	if err := put(bk, eventKey(e.Root, e.Seq), e); err != nil {
		return Event{}, err
	}
	return e, nil
}

// Events returns the events of root that pass f, in seq order.
func (t *Tx) Events(root string, f EventFilter) ([]Event, error) {
	bk := t.tx.Bucket(bktEvent)
	start := prefixOf(root)
	c := bk.Cursor()
	var out []Event
	seek := start
	if f.FromSeq > 0 {
		seek = eventKey(root, f.FromSeq)
	}
	for k, v := c.Seek(seek); k != nil && bytes.HasPrefix(k, start); k, v = c.Next() {
		var e Event
		if err := json.Unmarshal(v, &e); err != nil {
			return nil, fmt.Errorf("catalog: decode %q: %w", k, err)
		}
		if !f.match(e) {
			continue
		}
		out = append(out, e)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, nil
}

// --- row tables (rows.go): <table> root NUL key -> opaque value ---

// rowBucket returns the bucket of the row table tb, for writing when write.
func (t *Tx) rowBucket(tb Table, write bool) (*bolt.Bucket, error) {
	if write && !t.write {
		return nil, errReadOnly
	}
	bk := t.tx.Bucket(bktRow(tb))
	if bk == nil {
		return nil, fmt.Errorf("catalog: unknown row table %q", tb)
	}
	return bk, nil
}

// GetRow returns the value of key in the row table t of root, ErrNotFound when there is none.
func (t *Tx) GetRow(root string, tb Table, k string) ([]byte, error) {
	bk, err := t.rowBucket(tb, false)
	if err != nil {
		return nil, err
	}
	raw := bk.Get(key(root, k))
	if raw == nil {
		return nil, ErrNotFound
	}
	return append([]byte(nil), raw...), nil
}

// PutRow stores val under key in the row table t of root.
func (t *Tx) PutRow(root string, tb Table, k string, val []byte) error {
	bk, err := t.rowBucket(tb, true)
	if err != nil {
		return err
	}
	if val == nil {
		val = []byte{}
	}
	return bk.Put(key(root, k), val)
}

// DeleteRow removes key from the row table t of root; a missing key is no error.
func (t *Tx) DeleteRow(root string, tb Table, k string) error {
	bk, err := t.rowBucket(tb, true)
	if err != nil {
		return err
	}
	return bk.Delete(key(root, k))
}

// ScanRows returns the rows of the table t of root that pass f, in bytewise key order.
func (t *Tx) ScanRows(root string, tb Table, f RowFilter) ([]Row, error) {
	bk, err := t.rowBucket(tb, false)
	if err != nil {
		return nil, err
	}
	base := prefixOf(root)
	pre := append(append([]byte(nil), base...), f.Prefix...)
	c := bk.Cursor()
	seek := pre
	if f.After != "" {
		seek = append(append([]byte(nil), base...), f.After...)
		seek = append(seek, 0) // strictly after
		if bytes.Compare(seek, pre) < 0 {
			seek = pre
		}
	}
	var out []Row
	for k, v := c.Seek(seek); k != nil && bytes.HasPrefix(k, pre); k, v = c.Next() {
		out = append(out, Row{Key: string(k[len(base):]), Val: append([]byte(nil), v...)})
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, nil
}

// DeleteRows removes every key with the prefix from the row table t of root and returns how many.
func (t *Tx) DeleteRows(root string, tb Table, prefix string) (int, error) {
	bk, err := t.rowBucket(tb, true)
	if err != nil {
		return 0, err
	}
	return deleteRange(bk, append(prefixOf(root), prefix...))
}
