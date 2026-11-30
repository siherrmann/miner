// Package retr is the query path of the knowledge workspace (plan
// lazy-query-time-graph, stage S5): retrieval over the atoms of the workspace
// (EmbeddingGemma 2 by a flat search on the device, BM25, fused with equal
// weights: one path, no rule on the question), the community frame of the hits
// (the entity and community graph that the graph package derived), the channel
// of exact edges (containment, calls, imports, declarations; read by Refs, not by
// the ranking) and the reconstruction of the text of every hit from its blob. It answers a question
// with a ranked list of atoms and the reason each one is there; it generates no
// answer text and builds no triples (those are later stages).
//
// The index of this package is ONE object of the blob store of the workspace,
// like the segments of the graph package; the catalog holds its hash.
package retr

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
)

// dataVersion identifies the layout and the rules that derive the index; a change
// rebuilds it.
const dataVersion = "retr-v4"

// Edge types of the exact channel.
const (
	xContains uint8 = iota
	xCalls
	xImports
	xDefines
)

// xTypeName names an exact edge type.
func xTypeName(t uint8) string {
	return [...]string{"contains", "calls", "imports", "defines"}[t]
}

// Blob is one document version of the index.
type Blob struct {
	Hash string
	Path string // a path of the blob (the first, sorted)
	Test bool   // a test file
	Tree bool   // the bytes live in the working tree, not in the blob store
}

// Chunk is one retrieval unit: a byte range of a blob.
type Chunk struct {
	Blob       uint32
	Start, End uint32
	Vec        uint32 // index of the vector (equal texts share one)
}

// XNode is a node of the exact channel: a heading of a document, a declared function or type, a package.
type XNode struct {
	Key    string
	Name   string
	Kind   string // sec, func, type, method, pkg, ...
	Test   bool
	Chunks []uint32 // the chunks that hold it (at most a few)
}

// XEdge is a directed exact edge A -> B.
type XEdge struct {
	A, B uint32
	Typ  uint8
}

// Data is the whole index.
type Data struct {
	Version  string
	Embedder string // signature of the vectors ("" = none)
	Dim      int
	Blobs    []Blob
	Chunks   []Chunk
	VecHash  []string // text hash of every distinct chunk text (the identity of its vector)
	Vec      []byte   // fp16, little endian, len(VecHash)*Dim values (a row of a missing vector is zero)
	Missing  []uint32 // the vectors (indexes into VecHash) that were not handed in: not in the vector channel, found by BM25 only

	// lexical postings: term i has the chunks PostChunk[PostOff[i]:PostOff[i+1]]
	Terms     []string // sorted
	PostOff   []uint32
	PostChunk []uint32
	PostTF    []uint16
	DocLen    []uint16 // token count of the chunk

	// entities: key i is mentioned in the chunks EntChunk[EntOff[i]:EntOff[i+1]];
	// chunk c mentions the entities ChunkEnt[ChunkOff[c]:ChunkOff[c+1]]
	EntKeys  []string // sorted
	EntOff   []uint32
	EntChunk []uint32
	ChunkOff []uint32
	ChunkEnt []uint32

	XNodes []XNode
	XEdges []XEdge

	Unresolved int // calls/imports that named something the workspace does not hold
}

// encode serializes the index as the bytes of its object.
func (d *Data) encode() ([]byte, error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(d); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// errCorrupt marks an index object whose tables do not fit together.
var errCorrupt = errors.New("retr: corrupt index object")

// maxDim bounds the vector length an index object may claim: wider than any
// embedding, small enough that the size checks of check cannot overflow.
const maxDim = 1 << 16

// decode reads an index object. The object comes from the blob store, so it is
// checked before any of its offsets is used: a corrupt object is an error, never
// a read outside a table.
func decode(b []byte) (*Data, error) {
	var d Data
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&d); err != nil {
		return nil, fmt.Errorf("retr: index object: %w", err)
	}
	if d.Version != dataVersion {
		return nil, fmt.Errorf("retr: index version %q, this binary reads %q (rebuild with 'index')", d.Version, dataVersion)
	}
	if err := d.check(); err != nil {
		return nil, err
	}
	return &d, nil
}

// check verifies that every offset table and every index of d points inside the
// table it names, so the readers of the index need no checks of their own.
func (d *Data) check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", errCorrupt, fmt.Sprintf(format, args...))
	}
	offsets := func(name string, off []uint32, count, target int) error {
		if len(off) != count+1 || off[0] != 0 || int(off[count]) != target {
			return bad("%s: %d offsets for %d rows of %d entries", name, len(off), count, target)
		}
		for i := 1; i < len(off); i++ {
			if off[i] < off[i-1] {
				return bad("%s: offset %d goes back", name, i)
			}
		}
		return nil
	}
	indexes := func(name string, xs []uint32, n int) error {
		for i, x := range xs {
			if int(x) >= n {
				return bad("%s: entry %d is %d, the table has %d", name, i, x, n)
			}
		}
		return nil
	}
	if d.Dim < 0 || d.Dim > maxDim {
		return bad("vector length %d", d.Dim)
	}
	if len(d.Vec) != len(d.VecHash)*d.Dim*2 {
		return bad("%d vector bytes for %d vectors of %d values", len(d.Vec), len(d.VecHash), d.Dim)
	}
	if err := indexes("missing vectors", d.Missing, len(d.VecHash)); err != nil {
		return err
	}
	for i, c := range d.Chunks {
		if int(c.Blob) >= len(d.Blobs) || int(c.Vec) >= len(d.VecHash) || c.Start >= c.End {
			return bad("chunk %d: blob %d, vector %d, range [%d,%d)", i, c.Blob, c.Vec, c.Start, c.End)
		}
	}
	if len(d.DocLen) != len(d.Chunks) {
		return bad("%d chunk lengths for %d chunks", len(d.DocLen), len(d.Chunks))
	}
	if len(d.PostTF) != len(d.PostChunk) {
		return bad("%d term frequencies for %d postings", len(d.PostTF), len(d.PostChunk))
	}
	if err := offsets("postings", d.PostOff, len(d.Terms), len(d.PostChunk)); err != nil {
		return err
	}
	if err := indexes("postings", d.PostChunk, len(d.Chunks)); err != nil {
		return err
	}
	if err := offsets("entity postings", d.EntOff, len(d.EntKeys), len(d.EntChunk)); err != nil {
		return err
	}
	if err := indexes("entity postings", d.EntChunk, len(d.Chunks)); err != nil {
		return err
	}
	if err := offsets("chunk entities", d.ChunkOff, len(d.Chunks), len(d.ChunkEnt)); err != nil {
		return err
	}
	if err := indexes("chunk entities", d.ChunkEnt, len(d.EntKeys)); err != nil {
		return err
	}
	for i, n := range d.XNodes {
		if err := indexes(fmt.Sprintf("exact node %d", i), n.Chunks, len(d.Chunks)); err != nil {
			return err
		}
	}
	for i, e := range d.XEdges {
		if int(e.A) >= len(d.XNodes) || int(e.B) >= len(d.XNodes) || e.Typ > xDefines {
			return bad("exact edge %d: %d -> %d of type %d", i, e.A, e.B, e.Typ)
		}
	}
	return nil
}
