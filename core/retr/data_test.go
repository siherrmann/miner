package retr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// smallData is a consistent index of two chunks of one blob, one term, one
// entity, two exact nodes and a vector of two values per chunk text.
func smallData() *Data {
	return &Data{
		Version: dataVersion, Embedder: "e", Dim: 2,
		Blobs:   []Blob{{Hash: "h", Path: "a.md"}},
		Chunks:  []Chunk{{Blob: 0, Start: 0, End: 4, Vec: 0}, {Blob: 0, Start: 4, End: 9, Vec: 1}},
		VecHash: []string{"v0", "v1"}, Vec: make([]byte, 8), Missing: []uint32{1},
		Terms: []string{"kauf"}, PostOff: []uint32{0, 2}, PostChunk: []uint32{0, 1}, PostTF: []uint16{1, 2}, DocLen: []uint16{1, 2},
		EntKeys: []string{"c:kauf"}, EntOff: []uint32{0, 1}, EntChunk: []uint32{1},
		ChunkOff: []uint32{0, 0, 1}, ChunkEnt: []uint32{0},
		XNodes: []XNode{{Key: "a", Chunks: []uint32{0}}, {Key: "b"}},
		XEdges: []XEdge{{A: 0, B: 1, Typ: xContains}},
	}
}

func TestXTypeName(t *testing.T) {
	t.Run("names every edge type", func(t *testing.T) {
		assert.Equal(t, "contains", xTypeName(xContains))
		assert.Equal(t, "calls", xTypeName(xCalls))
		assert.Equal(t, "imports", xTypeName(xImports))
		assert.Equal(t, "defines", xTypeName(xDefines))
	})
}

func TestData_encode(t *testing.T) {
	t.Run("decodes to the same index", func(t *testing.T) {
		raw, err := smallData().encode()
		require.NoError(t, err)
		d, err := decode(raw)
		require.NoError(t, err)
		assert.Equal(t, smallData(), d)
	})
}

func TestDecode(t *testing.T) {
	t.Run("bytes that are no index are an error", func(t *testing.T) {
		_, err := decode([]byte("not gob"))
		assert.ErrorContains(t, err, "index object")
	})
	t.Run("another version is an error", func(t *testing.T) {
		d := smallData()
		d.Version = "retr-v0"
		raw, err := d.encode()
		require.NoError(t, err)
		_, err = decode(raw)
		assert.ErrorContains(t, err, "rebuild")
	})
	t.Run("an index whose tables do not fit is an error", func(t *testing.T) {
		d := smallData()
		d.PostChunk[1] = 7
		raw, err := d.encode()
		require.NoError(t, err)
		_, err = decode(raw)
		assert.ErrorIs(t, err, errCorrupt)
	})
}

func TestData_check(t *testing.T) {
	t.Run("a consistent index passes", func(t *testing.T) {
		assert.NoError(t, smallData().check())
	})
	t.Run("an empty index passes", func(t *testing.T) {
		assert.NoError(t, (&Data{PostOff: []uint32{0}, EntOff: []uint32{0}, ChunkOff: []uint32{0}}).check())
	})
	for name, spoil := range map[string]func(d *Data){
		"a negative vector length":                     func(d *Data) { d.Dim = -1 },
		"a vector length beyond any embedding":         func(d *Data) { d.Dim = maxDim + 1; d.Vec = nil },
		"vector bytes of another size":                 func(d *Data) { d.Vec = d.Vec[:6] },
		"a missing vector that does not exist":         func(d *Data) { d.Missing[0] = 2 },
		"a chunk of a blob that does not exist":        func(d *Data) { d.Chunks[1].Blob = 1 },
		"a chunk of a vector that does not exist":      func(d *Data) { d.Chunks[0].Vec = 5 },
		"an empty chunk":                               func(d *Data) { d.Chunks[0].End = 0 },
		"chunk lengths of another count":               func(d *Data) { d.DocLen = d.DocLen[:1] },
		"term frequencies of another count":            func(d *Data) { d.PostTF = d.PostTF[:1] },
		"posting offsets of another count":             func(d *Data) { d.PostOff = []uint32{0} },
		"posting offsets that do not start at 0":       func(d *Data) { d.PostOff = []uint32{1, 2} },
		"posting offsets beyond the postings":          func(d *Data) { d.PostOff = []uint32{0, 3} },
		"offsets that go back":                         func(d *Data) { d.ChunkOff = []uint32{0, 1, 0} },
		"a posting of a chunk that does not exist":     func(d *Data) { d.PostChunk[0] = 2 },
		"an entity posting beyond the chunks":          func(d *Data) { d.EntChunk[0] = 9 },
		"entity offsets of another count":              func(d *Data) { d.EntOff = nil },
		"a chunk entity that does not exist":           func(d *Data) { d.ChunkEnt[0] = 1 },
		"an exact node of a chunk that does not exist": func(d *Data) { d.XNodes[1].Chunks = []uint32{2} },
		"an exact edge to a node that does not exist":  func(d *Data) { d.XEdges[0].B = 2 },
		"an exact edge of an unknown type":             func(d *Data) { d.XEdges[0].Typ = xDefines + 1 },
	} {
		t.Run(name+" is corrupt", func(t *testing.T) {
			d := smallData()
			spoil(d)
			assert.ErrorIs(t, d.check(), errCorrupt)
		})
	}
}

// FuzzDecode checks that any index object either fails to decode or can be read
// everywhere without a panic.
func FuzzDecode(f *testing.F) {
	raw, err := smallData().encode()
	require.NoError(f, err)
	f.Add(raw)
	f.Add(raw[:len(raw)/2])
	d := smallData()
	d.XEdges[0].Typ = 9
	bad, err := d.encode()
	require.NoError(f, err)
	f.Add(bad)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		d, err := decode(b)
		if err != nil {
			return
		}
		newLexical(d).score("kauf miete")
		x := &Index{D: d}
		for c := range d.Chunks {
			x.chunkEntities(c)
			x.path(c)
		}
		x.vecChunks()
		for i := range d.EntKeys {
			_ = d.EntChunk[d.EntOff[i]:d.EntOff[i+1]]
		}
		for _, e := range d.XEdges {
			xTypeName(e.Typ)
			_, _ = d.XNodes[e.A], d.XNodes[e.B]
		}
		if d.Dim > 0 {
			f, err := newFlatIndex(d.Vec, len(d.VecHash), d.Dim, flatKMax, 0, nil)
			require.NoError(t, err)
			require.Equal(t, len(d.VecHash), f.n)
		}
	})
}
