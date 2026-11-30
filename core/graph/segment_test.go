package graph

import (
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testNodes and testEdges are a small segment: self loops and zero counts are dropped.
var (
	testNodes = []node{{"a", 3, 1}, {"b", 5, 2}, {"c", 2, 1}, {"d", 9, 3}}
	testEdges = []edge{{0, 1, 2, 1}, {3, 1, 4, 2}, {2, 0, 1, 1}, {1, 1, 9, 9}, {2, 3, 0, 0}}
)

// testSegment parses the small segment.
func testSegment(t *testing.T) *Segment {
	t.Helper()
	data, err := encodeSegment(testNodes, testEdges)
	require.NoError(t, err)
	s, err := parseSegment(data)
	require.NoError(t, err)
	return s
}

func TestAlign8(t *testing.T) {
	for in, want := range map[uint64]uint64{0: 0, 1: 8, 8: 8, 9: 16} {
		t.Run(fmt.Sprintf("%d rounds up to %d", in, want), func(t *testing.T) {
			assert.Equal(t, want, align8(in))
		})
	}
}

func TestLittleEndian(t *testing.T) {
	t.Run("agrees with the byte order of the host", func(t *testing.T) {
		x := uint16(1)
		b := binary.NativeEndian.AppendUint16(nil, x)
		assert.Equal(t, b[0] == 1, littleEndian())
	})
}

func TestCheckNodes(t *testing.T) {
	t.Run("a count up to maxSegNodes passes", func(t *testing.T) {
		assert.NoError(t, checkNodes(maxSegNodes))
	})
	t.Run("a count beyond maxSegNodes is refused", func(t *testing.T) {
		assert.ErrorIs(t, checkNodes(maxSegNodes+1), model.ErrInvalid)
	})
}

func TestEncodeSegment(t *testing.T) {
	t.Run("unsorted nodes are refused", func(t *testing.T) {
		_, err := encodeSegment([]node{{"b", 1, 1}, {"a", 1, 1}}, nil)
		assert.ErrorContains(t, err, "sorted")
	})
	t.Run("an empty segment encodes", func(t *testing.T) {
		data, err := encodeSegment(nil, nil)
		require.NoError(t, err)
		s, err := parseSegment(data)
		require.NoError(t, err)
		assert.Zero(t, s.N())
		assert.Zero(t, int(s.m/2))
	})
	t.Run("the sections are 8-byte aligned", func(t *testing.T) {
		data, err := encodeSegment(testNodes, testEdges)
		require.NoError(t, err)
		for i := 3; i < 10; i++ {
			assert.Zero(t, binary.LittleEndian.Uint64(data[8+8*i:])%8, "section %d", i)
		}
	})
}

func BenchmarkEncodeSegment(b *testing.B) {
	nodes, edges := benchSegment(1_000_000)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := encodeSegment(nodes, edges); err != nil {
			b.Fatal(err)
		}
	}
}

// benchSegment is the node and edge table of a large co-occurrence graph.
func benchSegment(edges int) ([]node, []edge) {
	n, a, bs, _ := randomEdges(edges)
	nodes := make([]node, n)
	for i := range nodes {
		nodes[i] = node{Key: fmt.Sprintf("c:e%07d", i), Windows: 10, Blobs: 2}
	}
	es := make([]edge, len(a))
	for i := range a {
		es[i] = edge{A: uint32(a[i]), B: uint32(bs[i]), Cnt: 3, Blobs: 1}
	}
	return nodes, es
}

func TestRowSorter_Len(t *testing.T) {
	t.Run("is the length of the row", func(t *testing.T) {
		assert.Equal(t, 2, (&rowSorter{nbr: []uint32{1, 2}}).Len())
	})
}

func TestRowSorter_Less(t *testing.T) {
	t.Run("orders by neighbour", func(t *testing.T) {
		r := &rowSorter{nbr: []uint32{5, 2}}
		assert.True(t, r.Less(1, 0))
		assert.False(t, r.Less(0, 1))
	})
}

func TestRowSorter_Swap(t *testing.T) {
	t.Run("swaps the three slices together", func(t *testing.T) {
		r := &rowSorter{nbr: []uint32{1, 2}, cnt: []uint32{3, 4}, nbl: []uint32{5, 6}}
		r.Swap(0, 1)
		assert.Equal(t, &rowSorter{nbr: []uint32{2, 1}, cnt: []uint32{4, 3}, nbl: []uint32{6, 5}}, r)
	})
}

func TestU64s(t *testing.T) {
	b := binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, 7), 9)
	t.Run("views the values in place", func(t *testing.T) {
		assert.Equal(t, []uint64{7, 9}, u64s(b, 0, 2))
	})
	t.Run("no values is nil", func(t *testing.T) {
		assert.Nil(t, u64s(b, 16, 0))
	})
}

func TestU32s(t *testing.T) {
	b := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 7), 9)
	t.Run("views the values in place", func(t *testing.T) {
		assert.Equal(t, []uint32{9}, u32s(b, 4, 1))
	})
	t.Run("no values is nil", func(t *testing.T) {
		assert.Nil(t, u32s(b, 8, 0))
	})
}

// corruptSegments are encodings of the small segment with one field broken.
func corruptSegments(t testing.TB) map[string][]byte {
	data, err := encodeSegment(testNodes, testEdges)
	require.NoError(t, err)
	field := func(i int, v uint64) []byte {
		b := append([]byte(nil), data...)
		binary.LittleEndian.PutUint64(b[8+8*i:], v)
		return b
	}
	at := func(i int) uint64 { return binary.LittleEndian.Uint64(data[8+8*i:]) }
	nbr := append([]byte(nil), data...)
	binary.LittleEndian.PutUint32(nbr[at(4):], 99)
	offs := append([]byte(nil), data...)
	binary.LittleEndian.PutUint64(offs[at(3)+8:], 1<<40)
	keys := append([]byte(nil), data...)
	keys[at(10)] = 'z'
	return map[string][]byte{
		"a short header":                    data[:hdrSize-1],
		"a wrong magic":                     append([]byte("XXXXXXXX"), data[8:]...),
		"a cut tail":                        data[:len(data)-8],
		"a node count beyond the bytes":     field(0, 1<<62),
		"an edge count beyond the bytes":    field(1, 1<<62),
		"a key size beyond the bytes":       field(2, 1<<62),
		"a section beyond the bytes":        field(4, uint64(len(data))),
		"a section inside the header":       field(5, 8),
		"a misaligned section":              field(9, at(9)+1),
		"an edge to a node that is not one": nbr,
		"a row offset beyond the edges":     offs,
		"keys out of order":                 keys,
	}
}

func TestParseSegment(t *testing.T) {
	t.Run("reads what EncodeSegment wrote", func(t *testing.T) {
		s := testSegment(t)
		assert.Equal(t, 4, s.N())
		assert.Equal(t, 3, int(s.m/2), "self loops and zero counts are dropped")
	})
	t.Run("unaligned bytes are copied, not refused", func(t *testing.T) {
		data, err := encodeSegment(testNodes, testEdges)
		require.NoError(t, err)
		s, err := parseSegment(append([]byte{0}, data...)[1:])
		require.NoError(t, err)
		assert.Equal(t, "c", s.Key(2))
	})
	for name, b := range corruptSegments(t) {
		t.Run(name+" is refused", func(t *testing.T) {
			_, err := parseSegment(b)
			assert.Error(t, err)
		})
	}
}

func FuzzParseSegment(f *testing.F) {
	data, err := encodeSegment(testNodes, testEdges)
	require.NoError(f, err)
	f.Add(data)
	empty, err := encodeSegment(nil, nil)
	require.NoError(f, err)
	f.Add(empty)
	for _, b := range corruptSegments(f) {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := parseSegment(b)
		if err != nil {
			return
		}
		assert.LessOrEqual(t, s.bytes(), len(b)+8)
		for i := 0; i < s.N(); i++ {
			nbr, cnt, nbl := s.Row(i)
			require.Len(t, cnt, len(nbr))
			require.Len(t, nbl, len(nbr))
			for _, j := range nbr {
				_ = s.Key(int(j))
			}
			_ = s.windows(i)
			k, ok := s.Lookup(s.Key(i))
			assert.True(t, ok)
			assert.Equal(t, i, k)
		}
	})
}

func BenchmarkParseSegment(b *testing.B) {
	data, err := encodeSegment(benchSegment(1_000_000))
	require.NoError(b, err)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := parseSegment(data); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMonotone(t *testing.T) {
	for name, c := range map[string]struct {
		offs []uint64
		end  uint64
		want bool
	}{
		"from 0 to the end":     {[]uint64{0, 2, 2, 5}, 5, true},
		"a single 0 for none":   {[]uint64{0}, 0, true},
		"not starting at 0":     {[]uint64{1, 5}, 5, false},
		"not ending at the end": {[]uint64{0, 4}, 5, false},
		"going back":            {[]uint64{0, 4, 3, 5}, 5, false},
		"no offsets":            {nil, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, monotone(c.offs, c.end))
		})
	}
}

func TestSegment_close(t *testing.T) {
	t.Run("releases the bytes", func(t *testing.T) {
		s := testSegment(t)
		s.close()
		assert.Zero(t, s.bytes())
	})
	t.Run("a nil segment closes", func(t *testing.T) {
		assert.NotPanics(t, (*Segment)(nil).close)
	})
}

func TestSegment_N(t *testing.T) {
	t.Run("is the number of nodes", func(t *testing.T) {
		assert.Equal(t, 4, testSegment(t).N())
	})
}

func TestSegment_bytes(t *testing.T) {
	t.Run("is the size of the encoding", func(t *testing.T) {
		data, err := encodeSegment(testNodes, testEdges)
		require.NoError(t, err)
		assert.Equal(t, len(data), testSegment(t).bytes())
	})
}

func TestSegment_Key(t *testing.T) {
	t.Run("the keys in their order", func(t *testing.T) {
		s := testSegment(t)
		assert.Equal(t, []string{"a", "b", "c", "d"}, []string{s.Key(0), s.Key(1), s.Key(2), s.Key(3)})
	})
}

func TestSegment_windows(t *testing.T) {
	t.Run("the windows of a node", func(t *testing.T) {
		assert.Equal(t, 5, testSegment(t).windows(1))
	})
}

func TestSegment_Row(t *testing.T) {
	t.Run("the neighbours sorted with their pair counts", func(t *testing.T) {
		nbr, cnt, nbl := testSegment(t).Row(1)
		assert.Equal(t, []uint32{0, 3}, nbr)
		assert.Equal(t, []uint32{2, 4}, cnt)
		assert.Equal(t, []uint32{1, 2}, nbl)
	})
}

func TestSegment_Lookup(t *testing.T) {
	s := testSegment(t)
	t.Run("finds a key", func(t *testing.T) {
		i, ok := s.Lookup("d")
		assert.True(t, ok)
		assert.Equal(t, 3, i)
	})
	t.Run("an unknown key is not found", func(t *testing.T) {
		_, ok := s.Lookup("zz")
		assert.False(t, ok)
		_, ok = s.Lookup("")
		assert.False(t, ok)
	})
}
