package graph

import (
	"testing"

	"github.com/siherrmann/miner/core/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// smallGraph is a graph of four nodes: a-b-c a path, d alone; a and b are fine
// community 1, c is 2, d is no node of the community graph.
func smallGraph(t *testing.T) *Graph {
	t.Helper()
	data, err := encodeSegment([]node{{"a", 3, 1}, {"b", 5, 2}, {"c", 2, 1}, {"d", 9, 3}}, []edge{{0, 1, 4, 1}, {1, 2, 2, 1}})
	require.NoError(t, err)
	seg, err := parseSegment(data)
	require.NoError(t, err)
	p := &Partition{Fine: []uint32{1, 1, 2, 0}, Coarse: []uint32{7, 7, 7, 0}, Parent: map[uint32]uint32{1: 7, 2: 7}}
	p.count()
	return &Graph{Seg: seg, Part: p}
}

func TestOpen(t *testing.T) {
	t.Run("a workspace without a graph opens empty", func(t *testing.T) {
		ws, _ := newWS(t)
		g, err := Open(ctx, ws)
		require.NoError(t, err)
		assert.Nil(t, g.Seg)
		assert.Nil(t, g.Part)
		assert.NoError(t, g.Close())
	})
	t.Run("a built graph opens with its segment and partition", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 3, 8))
		build(t, ws, eng, &fakeModel{})
		g, err := Open(ctx, ws)
		require.NoError(t, err)
		defer g.Close()
		require.NotNil(t, g.Seg)
		require.NotNil(t, g.Part)
		assert.Equal(t, g.Seg.N(), len(g.Part.Fine))
		assert.Equal(t, g.State.SegSeq, g.Part.SegSeq)
	})
	t.Run("a partition of an older segment is not used", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 3, 8))
		build(t, ws, eng, &fakeModel{})
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		st.SegSeq++
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return putState(tx, ws.RootID, st) }))
		g, err := Open(ctx, ws)
		require.NoError(t, err)
		defer g.Close()
		assert.NotNil(t, g.Seg)
		assert.Nil(t, g.Part)
	})
	t.Run("a partition that does not fit the segment is an error", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 3, 8))
		build(t, ws, eng, &fakeModel{})
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		part, err := ws.Blobs.Put(ctx, encodePartition(&Partition{SegSeq: st.SegSeq, Fine: []uint32{1}, Coarse: []uint32{1}}))
		require.NoError(t, err)
		st.Part = part
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return putState(tx, ws.RootID, st) }))
		_, err = Open(ctx, ws)
		assert.ErrorContains(t, err, "partition of 1 nodes")
	})
	t.Run("a missing segment object is an error", func(t *testing.T) {
		ws, _ := newWS(t)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return putState(tx, ws.RootID, State{Seg: "0000", SegSeq: 1}) }))
		_, err := Open(ctx, ws)
		assert.Error(t, err)
	})
}

func TestGraph_Close(t *testing.T) {
	t.Run("releases the segment", func(t *testing.T) {
		g := smallGraph(t)
		require.NoError(t, g.Close())
		assert.Zero(t, g.Seg.bytes())
	})
	t.Run("a graph without segment closes", func(t *testing.T) {
		assert.NoError(t, (&Graph{}).Close())
	})
}

func TestGraph_Communities(t *testing.T) {
	g := smallGraph(t)
	t.Run("fine communities are largest first with their parent and top members by windows", func(t *testing.T) {
		assert.Equal(t, []Community{
			{ID: 1, Parent: 7, Size: 2, Members: []string{"b"}},
			{ID: 2, Parent: 7, Size: 1, Members: []string{"c"}},
		}, g.Communities("fine", 1))
	})
	t.Run("coarse communities have no parent", func(t *testing.T) {
		assert.Equal(t, []Community{{ID: 7, Size: 3, Members: []string{"b", "a", "c"}}}, g.Communities("coarse", 10))
	})
	t.Run("a graph without partition has none", func(t *testing.T) {
		assert.Nil(t, (&Graph{Seg: g.Seg}).Communities("fine", 3))
	})
}
