// Package rowstore keeps what a model read out of a text -- the token ids and the contextual rows of one layer -- so that a model reads every unit once. The miner knows no
// model: the rows come from outside (the model runner through the application) and are stored under a SIGNATURE that names everything that changes them (model file,
// layer, how the text was cut and tokenised). Rows of another signature are never mixed in: a store is opened for one signature and lives in its own directory.
//
//	Open      the store of one signature under dir (created on first use)
//	Missing   the keys without rows (incremental: only what is new is read by the model)
//	Put       store the rows of one key (append-only, a torn last record is cut off on the next Open)
//	View      the rows of a list of keys as views into the memory-mapped data file (no second copy on disk): the bytes a point cloud is built from
//
// A key is the caller's identity of what the model read (e.g. the hash of the token ids). Types at this door are plain: strings, []int32, []float32, []byte.
package rowstore

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/siherrmann/miner/core/system"
)

const (
	recordMagic = 0x31574f52 // "ROW1"
	metaFile    = "meta.json"
	dataFile    = "rows.dat"
	// maxD bounds the row width a meta file may claim: wider than any hidden layer, and small enough
	// that the size of a record (rows * D * 4) cannot overflow.
	maxD = 1 << 20
)

// meta is the content of meta.json: the signature of the store and its row width.
type meta struct {
	Signature string `json:"signature"`
	D         int    `json:"d"`
}

// entry locates the rows of one key in rows.dat.
type entry struct {
	off int64 // offset of the token ids in rows.dat
	n   int   // rows (= token ids)
}

// Store is the row store of one signature. Its files are opened through an
// os.Root of its directory, so no name reaches anything outside it.
type Store struct {
	dir  string
	root *os.Root
	m    meta
	idx  map[string]entry
	data *os.File
	end  int64 // the end of the last whole record: where the next Put writes
}

// Name is the name of the directory of the store of signature sig under its
// root.
func Name(sig string) string {
	h := sha256.Sum256([]byte(sig))
	return hex.EncodeToString(h[:8])
}

// Dir is the directory of the store of signature sig under root.
func Dir(root, sig string) string { return filepath.Join(root, Name(sig)) }

// Files are the files of the store of signature sig, slash-separated and
// relative to its root: what a copy of the store (knowledge.Workspace's cache of the
// rows) has to carry. The data file comes first: a copy made in this order
// never has a meta file naming rows its data file does not hold yet.
func Files(sig string) []string {
	return []string{Name(sig) + "/" + dataFile, Name(sig) + "/" + metaFile}
}

// Open opens (or creates) the store of signature sig under root.
func Open(root, sig string) (*Store, error) {
	if sig == "" {
		return nil, errors.New("rowstore: empty signature")
	}
	dir := Dir(root, sig)
	// The rows are what a model read out of the project's texts: readable by the user only.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("rowstore: %w", err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("rowstore: %w", err)
	}
	s := &Store{dir: dir, root: r, m: meta{Signature: sig}, idx: map[string]entry{}}
	if err := s.open(sig); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// open reads the meta file of the store of signature sig and opens and scans
// its data file.
func (s *Store) open(sig string) error {
	if b, err := s.root.ReadFile(metaFile); err == nil {
		var m meta
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("rowstore: %s: %w", metaFile, err)
		}
		if m.Signature != sig {
			return fmt.Errorf("rowstore: %s holds signature %q, not %q", s.dir, m.Signature, sig)
		}
		if m.D < 0 || m.D > maxD {
			return fmt.Errorf("rowstore: %s: row width %d", metaFile, m.D)
		}
		s.m = m
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rowstore: %w", err)
	}
	f, err := s.root.OpenFile(dataFile, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("rowstore: %w", err)
	}
	s.data = f
	return s.scan()
}

// scan rebuilds the index from rows.dat and cuts off a torn last record. Only the end of the file is
// read as torn: a read that fails for another reason is an error, so it never truncates whole records.
func (s *Store) scan() error {
	st, err := s.data.Stat()
	if err != nil {
		return fmt.Errorf("rowstore: %w", err)
	}
	size := st.Size()
	// only the record heads are read; the payload is skipped by its size
	var off int64
	var hdr [6 + 1<<16 + 4]byte
	for off < size {
		if _, err := s.data.ReadAt(hdr[:6], off); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("rowstore: %s: %w", dataFile, err)
		}
		if binary.LittleEndian.Uint32(hdr[:4]) != recordMagic {
			return fmt.Errorf("rowstore: %s: bad record at %d", dataFile, off)
		}
		kl := int(binary.LittleEndian.Uint16(hdr[4:]))
		kb := hdr[6 : 6+kl+4]
		if _, err := s.data.ReadAt(kb, off+6); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("rowstore: %s: %w", dataFile, err)
		}
		n := int(binary.LittleEndian.Uint32(kb[kl:]))
		payload := int64(n)*4 + int64(n)*int64(s.m.D)*4
		start := off + 6 + int64(kl) + 4
		if start+payload > size {
			break
		}
		s.idx[string(kb[:kl])] = entry{off: start, n: n}
		off = start + payload
	}
	if off < size {
		if err := s.data.Truncate(off); err != nil {
			return fmt.Errorf("rowstore: cut the torn record: %w", err)
		}
	}
	s.end = off
	return nil
}

// Missing returns the keys without rows, each once, in their first order.
func (s *Store) Missing(keys []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range keys {
		if _, ok := s.idx[k]; !ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// Put stores the rows of key: tokens[i] is the token id of row i, rows holds len(tokens) rows of D floats. A key already stored is left as it is.
func (s *Store) Put(key string, tokens []int32, rows []float32) error {
	if key == "" || len(key) > math.MaxUint16 {
		return fmt.Errorf("rowstore: key of %d bytes", len(key))
	}
	if len(tokens) == 0 || len(rows) == 0 || len(rows)%len(tokens) != 0 || len(rows)/len(tokens) > maxD {
		return fmt.Errorf("rowstore: %d floats for %d rows", len(rows), len(tokens))
	}
	d := len(rows) / len(tokens)
	if s.m.D == 0 {
		m := meta{Signature: s.m.Signature, D: d}
		b, err := json.Marshal(m)
		if err != nil {
			return fmt.Errorf("rowstore: %w", err)
		}
		if err := s.root.WriteFile(metaFile, b, 0o600); err != nil {
			return fmt.Errorf("rowstore: %w", err)
		}
		s.m = m
	} else if d != s.m.D {
		return fmt.Errorf("rowstore: rows of width %d, the store holds %d", d, s.m.D)
	}
	if _, ok := s.idx[key]; ok {
		return nil
	}
	n, err := rowCount(len(tokens))
	if err != nil {
		return fmt.Errorf("rowstore: put %q: %w", key, err)
	}
	buf := make([]byte, 6+len(key)+4+len(tokens)*4+len(rows)*4)
	binary.LittleEndian.PutUint32(buf, recordMagic)
	binary.LittleEndian.PutUint16(buf[4:], uint16(len(key))) // #nosec G115 -- len(key) <= math.MaxUint16, checked at the top
	copy(buf[6:], key)
	p := 6 + len(key)
	binary.LittleEndian.PutUint32(buf[p:], n)
	p += 4
	start := s.end + int64(p)
	for _, t := range tokens {
		binary.LittleEndian.PutUint32(buf[p:], uint32(t)) // #nosec G115 -- a token id is stored as its 32 bits; View reads them back the same way
		p += 4
	}
	for _, v := range rows {
		binary.LittleEndian.PutUint32(buf[p:], math.Float32bits(v))
		p += 4
	}
	if _, err := s.data.WriteAt(buf, s.end); err != nil {
		return fmt.Errorf("rowstore: put %q: %w", key, err)
	}
	s.end += int64(len(buf))
	s.idx[key] = entry{off: start, n: len(tokens)}
	return nil
}

// rowCount converts the rows of one record to the uint32 the record stores,
// so a record too long for it fails with an error instead of wrapping.
func rowCount(n int) (uint32, error) {
	if n < 0 || n > math.MaxUint32 {
		return 0, fmt.Errorf("rowstore: %d rows do not fit in one record", n)
	}
	return uint32(n), nil
}

// Close syncs and closes the store.
func (s *Store) Close() error {
	var err error
	if s.data != nil {
		err = s.data.Sync()
		if cerr := s.data.Close(); err == nil {
			err = cerr
		}
		s.data = nil
	}
	if s.root != nil {
		if cerr := s.root.Close(); err == nil {
			err = cerr
		}
		s.root = nil
	}
	return err
}

// View is a read-only mapping of the data file of the store and the rows of a list of keys in it: nothing is copied, a key's rows are a slice of the mapping.
//
//	Offs    unit boundaries: key i owns rows [Offs[i], Offs[i+1]) of the concatenation
//	Tokens  [N] token id of every row, in key order (copied: a few bytes per row)
//	Rows    per key its rows, [n_i x D] float32 little endian (views into the mapping)
type View struct {
	D, N   int
	Offs   []int
	Tokens []int32
	Rows   [][]byte
	f      *os.File // the data file, open while mapped
	data   []byte   // the mapping
}

// CopyRange writes the rows lo..hi-1 of the concatenation (in key order) into dst (len(dst) >= (hi-lo) * D * 4) and returns the bytes written: a
// large store is handed over in chunks, so neither side holds all rows at once.
func (v *View) CopyRange(lo, hi int, dst []byte) int {
	lo, hi = max(lo, 0), min(hi, v.N)
	rb := v.D * 4
	o := 0
	for i := 0; i+1 < len(v.Offs) && lo < hi; i++ {
		a, b := v.Offs[i], v.Offs[i+1]
		if b <= lo {
			continue
		}
		if a >= hi {
			break
		}
		from, to := max(a, lo)-a, min(b, hi)-a
		o += copy(dst[o:], v.Rows[i][from*rb:to*rb])
	}
	return o
}

// Close unmaps the view.
func (v *View) Close() error {
	var err error
	if v.data != nil {
		err = system.Sys.Munmap(v.data)
		v.data = nil
	}
	if v.f != nil {
		if cerr := v.f.Close(); err == nil {
			err = cerr
		}
		v.f = nil
	}
	return err
}

// View maps the data file and returns the rows of keys in that order (a key may repeat). Every key must be stored. The mapping covers the file as it is now:
// rows put later need a new view.
func (s *Store) View(keys []string) (*View, error) {
	if len(keys) == 0 {
		return nil, errors.New("rowstore: empty view")
	}
	v := &View{D: s.m.D, Offs: make([]int, 1, len(keys)+1)}
	for _, k := range keys {
		e, ok := s.idx[k]
		if !ok {
			return nil, fmt.Errorf("rowstore: key %q has no rows", k)
		}
		v.N += e.n
		v.Offs = append(v.Offs, v.N)
	}
	f, err := s.root.Open(dataFile)
	if err != nil {
		return nil, fmt.Errorf("rowstore: %w", err)
	}
	data, err := system.Sys.MmapReadOnly(f, int(s.end))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("rowstore: map %s: %w", dataFile, err), f.Close())
	}
	v.f, v.data = f, data
	v.Tokens = make([]int32, 0, v.N)
	v.Rows = make([][]byte, len(keys))
	for i, k := range keys {
		e := s.idx[k]
		tb := data[e.off : e.off+int64(e.n)*4]
		for j := 0; j < e.n; j++ {
			v.Tokens = append(v.Tokens, int32(binary.LittleEndian.Uint32(tb[j*4:]))) // #nosec G115 -- the 32 bits Put stored of a token id, read back the same way
		}
		r0 := e.off + int64(e.n)*4
		v.Rows[i] = data[r0 : r0+int64(e.n)*int64(s.m.D)*4]
	}
	return v, nil
}
