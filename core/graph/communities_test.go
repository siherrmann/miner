package graph

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultParams(t *testing.T) {
	t.Run("are the documented numbers", func(t *testing.T) {
		p := defaultParams()
		assert.Equal(t, 1.0, p.GammaFine)
		assert.Equal(t, 0.5, p.GammaCoarse)
		assert.Equal(t, 2, p.MinNodeWindows)
		assert.Less(t, p.HubSoft, p.HubHard)
		assert.Equal(t, 48, p.MaxWindowKeys)
	})
}

func TestParams_damp(t *testing.T) {
	p := defaultParams()
	for name, c := range map[string]struct {
		windows int
		total   int64
		want    float64
	}{
		"a small corpus is not damped":          {50, 99, 1},
		"a rare entity is not damped":           {1, 1000, 1},
		"an entity at the soft limit is not":    {10, 1000, 1},
		"halfway between the limits is half":    {30, 1000, 0.5},
		"an entity at the hard limit is zero":   {50, 1000, 0},
		"an entity above the hard limit is too": {500, 1000, 0},
	} {
		t.Run(name, func(t *testing.T) {
			assert.InDelta(t, c.want, p.damp(c.windows, c.total), 1e-9)
		})
	}
}

func TestBuildWGraph(t *testing.T) {
	// a and b co-occur often, a and c once; d is seen once and is no node
	data, err := encodeSegment([]node{{"a", 4, 1}, {"b", 4, 1}, {"c", 4, 1}, {"d", 1, 1}}, []edge{{0, 1, 3, 1}, {0, 2, 1, 1}, {0, 3, 1, 1}})
	require.NoError(t, err)
	seg, err := parseSegment(data)
	require.NoError(t, err)
	b := buildWGraph(seg, 20, defaultParams())

	t.Run("an entity in too few windows is no node", func(t *testing.T) {
		assert.Equal(t, []int32{0, 1, 2}, b.Node)
		assert.Equal(t, []int32{0, 1, 2, -1}, b.Index)
	})
	t.Run("the weight is the positive PMI times ln(1+count)", func(t *testing.T) {
		require.Equal(t, 3, b.G.N)
		w := map[[2]int32]float64{}
		for i := 0; i < b.G.N; i++ {
			for p := b.G.Off[i]; p < b.G.Off[i+1]; p++ {
				w[[2]int32{int32(i), b.G.Adj[p]}] = b.G.W[p]
			}
		}
		assert.InDelta(t, math.Log(20*3.0/16)*math.Log1p(3), w[[2]int32{0, 1}], 1e-9)
		assert.InDelta(t, math.Log(20*1.0/16)*math.Log1p(1), w[[2]int32{0, 2}], 1e-9)
	})
	t.Run("a pair below chance is no edge", func(t *testing.T) {
		low := buildWGraph(seg, 5, defaultParams())
		assert.Len(t, low.G.Adj, 0, "5*3/16 < 1: no positive PMI")
	})
}

func TestEncodePartition(t *testing.T) {
	t.Run("the parents are written in ID order", func(t *testing.T) {
		p := &Partition{Fine: []uint32{1, 2}, Coarse: []uint32{3, 3}, Parent: map[uint32]uint32{2: 3, 1: 3}}
		b := encodePartition(p)
		assert.Equal(t, partMagic, string(b[:8]))
		assert.Len(t, b, 40+8*2+8*2)
		assert.Equal(t, uint32(1), binary.LittleEndian.Uint32(b[56:]))
		assert.Equal(t, uint32(2), binary.LittleEndian.Uint32(b[64:]))
		assert.Equal(t, b, encodePartition(p), "the encoding is deterministic")
	})
}

// testPartition is a partition of three nodes, one outside the community graph.
func testPartition() *Partition {
	p := &Partition{SegSeq: 9, NextFine: 3, NextCoarse: 2, Fine: []uint32{1, 2, 0}, Coarse: []uint32{1, 1, 0}, Parent: map[uint32]uint32{1: 1, 2: 1}}
	p.count()
	return p
}

func TestDecodePartition(t *testing.T) {
	t.Run("reads what EncodePartition wrote, with the sizes", func(t *testing.T) {
		got, err := decodePartition(encodePartition(testPartition()))
		require.NoError(t, err)
		assert.Equal(t, testPartition(), got)
	})
	good := encodePartition(testPartition())
	huge := append([]byte(nil), good...)
	binary.LittleEndian.PutUint64(huge[8:], 1<<61) // 8*n wraps to 0
	for name, b := range map[string][]byte{
		"a short header":                 good[:39],
		"a wrong magic":                  append([]byte("XXXXXXXX"), good[8:]...),
		"a cut tail":                     good[:len(good)-1],
		"a node count that overflows":    huge,
		"a parent count beyond the size": append(good[:32:32], 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x0f),
	} {
		t.Run(name+" is refused", func(t *testing.T) {
			_, err := decodePartition(b)
			assert.Error(t, err)
		})
	}
}

func FuzzDecodePartition(f *testing.F) {
	f.Add(encodePartition(testPartition()))
	f.Add(encodePartition(&Partition{}))
	f.Add([]byte(partMagic))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := decodePartition(b)
		if err != nil {
			return
		}
		require.Len(t, p.Coarse, len(p.Fine))
		assert.LessOrEqual(t, 8*len(p.Fine)+8*len(p.Parent), len(b), "the counts are bounded by the bytes")
		for id := range p.Size {
			assert.NotZero(t, id, "0 is no community")
		}
	})
}

func TestPartition_count(t *testing.T) {
	t.Run("sizes of the fine and coarse communities without the non-nodes", func(t *testing.T) {
		p := testPartition()
		assert.Equal(t, map[uint32]int{1: 1, 2: 1}, p.Size)
		assert.Equal(t, map[uint32]int{1: 2}, p.CoarseSize)
	})
}

func TestComputeCommunities(t *testing.T) {
	t.Run("an empty segment has no communities", func(t *testing.T) {
		data, err := encodeSegment(nil, nil)
		require.NoError(t, err)
		seg, err := parseSegment(data)
		require.NoError(t, err)
		part, rep, err := computeCommunities(ctx, seg, 0, nil, nil, nil, defaultParams())
		require.NoError(t, err)
		assert.Empty(t, part.Fine)
		assert.Zero(t, rep.Fine)
		assert.Equal(t, uint32(1), part.NextFine, "IDs start at 1: 0 is no node")
	})

	t.Run("community IDs survive a small change", func(t *testing.T) {
		files := corpus(8, 16, 14)
		ws, eng := newWS(t)
		putAll(t, ws, files)
		m := &fakeModel{}
		rep := build(t, ws, eng, m)
		require.True(t, rep.CommRan)
		assert.False(t, rep.Comm.Warm)
		assert.Greater(t, rep.Comm.Fine, 3)
		assert.Greater(t, rep.Comm.ModFine, 0.3)
		first, err := Open(ctx, ws)
		require.NoError(t, err)
		require.NotEmpty(t, first.Communities("fine", 5))
		firstKeys := map[string]uint32{}
		for i := 0; i < first.Seg.N(); i++ {
			firstKeys[first.Seg.Key(i)] = first.Part.Fine[i]
		}
		// terms of one topic are mostly together
		for _, c := range first.Communities("fine", 100) {
			tc := map[string]int{}
			for _, k := range c.Members {
				if strings.HasPrefix(k, "c:term") {
					tc[string(k[6])]++
				} else {
					tc[""]++
				}
			}
			best := 0
			for _, n := range tc {
				best = max(best, n)
			}
			assert.GreaterOrEqual(t, float64(best)/float64(len(c.Members)), 0.7, "community %d: %v", c.ID, tc)
		}
		first.Close()

		p := "t2/d04.md"
		files[p] = strings.Replace(files[p], "handelt von", "berichtet von", 1)
		put(t, ws, p, files[p])
		rep = build(t, ws, eng, m)
		require.True(t, rep.CommRan)
		assert.True(t, rep.Comm.Warm, "a small change warm-starts from the previous partition")
		assert.GreaterOrEqual(t, rep.Comm.SameFine, 0.98)
		assert.GreaterOrEqual(t, rep.Comm.SameCoarse, 0.98)

		g, err := Open(ctx, ws)
		require.NoError(t, err)
		same, total := 0, 0
		for i := 0; i < g.Seg.N(); i++ {
			if old, ok := firstKeys[g.Seg.Key(i)]; ok && old != 0 {
				total++
				if g.Part.Fine[i] == old {
					same++
				}
			}
		}
		g.Close()
		require.Greater(t, total, 0)
		assert.GreaterOrEqual(t, float64(same)/float64(total), 0.98)

		// a larger change (a whole topic removed) keeps the IDs of the other topics
		for k := range files {
			if strings.HasPrefix(k, "t5/") {
				_, err := ws.Delete(ctx, k)
				require.NoError(t, err)
			}
		}
		rep = build(t, ws, eng, m)
		require.True(t, rep.CommRan)
		assert.GreaterOrEqual(t, rep.Comm.SameFine, 0.95)
	})

	t.Run("a full recount computes the communities afresh and keeps the IDs that survive", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(4, 4, 12))
		build(t, ws, eng, &fakeModel{})
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.PutRow(ws.RootID, catalog.TableAlias, "c:terma01", []byte("c:terma02"))
		}))
		rep := build(t, ws, eng, &fakeModel{})
		require.True(t, rep.Sync.Full, "an alias changed: recount")
		require.True(t, rep.CommRan)
		assert.False(t, rep.Comm.Warm, "everything may have moved: no warm start")
		assert.Greater(t, rep.Comm.SameFine, 0.8)
	})
}

func TestStabilize(t *testing.T) {
	t.Run("a community takes the ID of the previous one it overlaps most", func(t *testing.T) {
		next := uint32(10)
		ids := stabilize([]int32{0, 0, 1, 1}, []uint32{5, 5, 6, 6}, []bool{true, true, true, true}, map[uint32]int{5: 2, 6: 2}, &next)
		assert.Equal(t, []uint32{5, 5, 6, 6}, ids)
		assert.Equal(t, uint32(10), next, "no fresh ID was needed")
	})
	t.Run("a new community gets a fresh ID", func(t *testing.T) {
		next := uint32(10)
		ids := stabilize([]int32{0, 1}, []uint32{5, 0}, []bool{true, false}, map[uint32]int{5: 1}, &next)
		assert.Equal(t, []uint32{5, 10}, ids)
		assert.Equal(t, uint32(11), next)
	})
	t.Run("an ID goes to one community only", func(t *testing.T) {
		next := uint32(10)
		ids := stabilize([]int32{0, 0, 1, 1}, []uint32{5, 5, 5, 5}, []bool{true, true, true, true}, map[uint32]int{5: 4}, &next)
		assert.Equal(t, []uint32{5, 5, 10, 10}, ids, "a split keeps the ID for one half")
	})
	t.Run("a small overlap does not carry the ID", func(t *testing.T) {
		next := uint32(10)
		ids := stabilize([]int32{0, 0, 0, 0, 0, 0}, []uint32{5, 0, 0, 0, 0, 0}, []bool{true, false, false, false, false, false}, map[uint32]int{5: 10}, &next)
		assert.Equal(t, uint32(10), ids[0], "Jaccard 1/15 is below 0.2")
	})
}
