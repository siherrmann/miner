package retr

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultParams(t *testing.T) {
	t.Run("RRF k 60 over lists of 100", func(t *testing.T) {
		assert.Equal(t, Params{RRFk: 60, ListN: 100}, defaultParams())
	})
}

func TestIndex_Query(t *testing.T) {
	ws, x := newIndex(t)
	emb := fakeEmb{dim: 64}
	t.Run("the text of a hit is the blob's bytes at the chunk's range", func(t *testing.T) {
		q := "Wie ist die Schriftform der Kuendigung geregelt?"
		r, err := x.Query(ctx, q, Options{K: 3, Vector: emb.vec(q), VectorSig: "fake-bow"})
		require.NoError(t, err)
		require.NotEmpty(t, r.Atoms)
		top := r.Atoms[0]
		assert.Equal(t, "tg.md", top.Path)
		assert.Contains(t, top.Text, "Schriftform")
		assert.NotEmpty(t, top.Why)
		raw, err := fileBytes(ctx, ws, "tg.md")
		require.NoError(t, err)
		assert.Equal(t, string(raw[top.Start:top.End]), top.Text, "byte exact")
		assert.Equal(t, 1+strings.Count(string(raw[:top.Start]), "\n"), top.Line)
		assert.True(t, r.Dense, "the fusion is made of the two lists, from the same call")
		assert.NotEmpty(t, r.Lists["bm25"])
		assert.NotEmpty(t, r.Lists["vec"])
		assert.Regexp(t, "vec #[0-9]+", strings.Join(top.Why, ";"), "the vector stage is named for what it is, not for a model")
		assert.Equal(t, top.Chunk, r.Lists["fused"][0])
	})
	// The pipeline does not read the question: a "who calls X" question is not
	// answered by the exact channel (that is what Refs is for).
	t.Run("the ranking has no rule on the question", func(t *testing.T) {
		r, err := x.Query(ctx, "Wer ruft Compute auf?", Options{K: 5})
		require.NoError(t, err)
		require.NotEmpty(t, r.Atoms)
		for _, a := range r.Atoms {
			assert.NotContains(t, strings.Join(a.Why, ";"), "exact", "no exact channel in the ranking")
			assert.NotContains(t, strings.Join(a.Why, ";"), "graph:", "no walk in the ranking")
			assert.Regexp(t, "bm25|vec", strings.Join(a.Why, ";"))
		}
	})
	q := emb.vec("Kuendigung")
	t.Run("a vector of another embedder is refused", func(t *testing.T) {
		_, err := x.Query(ctx, "Kuendigung", Options{K: 3, Vector: q, VectorSig: "other"})
		assert.ErrorContains(t, err, "vectors of")
	})
	t.Run("a vector of another length is refused", func(t *testing.T) {
		_, err := x.Query(ctx, "Kuendigung", Options{K: 3, Vector: q[:10], VectorSig: "fake-bow"})
		assert.ErrorContains(t, err, "10 values")
	})
	t.Run("a vector of the index's embedder takes part", func(t *testing.T) {
		r, err := x.Query(ctx, "Kuendigung", Options{K: 3, Vector: q, VectorSig: "fake-bow"})
		require.NoError(t, err)
		assert.True(t, r.Dense)
	})
	t.Run("no question vector: BM25 alone", func(t *testing.T) {
		r, err := x.Query(ctx, "Kuendigung", Options{K: 3})
		require.NoError(t, err)
		assert.False(t, r.Dense)
		assert.Empty(t, r.Lists["vec"])
		assert.NotEmpty(t, r.Lists["bm25"])
	})
	t.Run("K defaults to 10", func(t *testing.T) {
		r, err := x.Query(ctx, "Kuendigung", Options{Vector: q})
		require.NoError(t, err)
		assert.Len(t, r.Atoms, len(x.D.Chunks), "fewer chunks than 10: all of them")
	})
}

func TestHitChunks(t *testing.T) {
	t.Run("the chunks in order, each once", func(t *testing.T) {
		assert.Equal(t, []int{3, 1, 2}, hitChunks([]Hit{{3, 1}, {1, 0.9}, {3, 0.8}, {2, 0.1}}))
	})
	t.Run("no hits give an empty list", func(t *testing.T) {
		assert.Empty(t, hitChunks(nil))
	})
}

func TestRankedChunks(t *testing.T) {
	m := map[int]float64{4: 0.1, 2: 0.5, 7: 0.5, 1: 0.3}
	t.Run("best first, ties by chunk", func(t *testing.T) {
		assert.Equal(t, []int{2, 7, 1, 4}, rankedChunks(m, 10))
	})
	t.Run("at most n", func(t *testing.T) {
		assert.Equal(t, []int{2, 7}, rankedChunks(m, 2))
	})
}

func TestIndex_vecChunks(t *testing.T) {
	t.Run("lists the chunks that share each vector", func(t *testing.T) {
		x := &Index{D: &Data{VecHash: []string{"a", "b"}, Chunks: []Chunk{{Vec: 1}, {Vec: 0}, {Vec: 1}}}}
		assert.Equal(t, [][]uint32{{1}, {0, 2}}, x.vecChunks())
	})
	t.Run("the list is computed once", func(t *testing.T) {
		x := &Index{D: &Data{VecHash: []string{"a"}, Chunks: []Chunk{{Vec: 0}}}}
		first := x.vecChunks()
		x.D.Chunks = append(x.D.Chunks, Chunk{Vec: 0})
		assert.Equal(t, first, x.vecChunks())
	})
}

func TestIndex_fill(t *testing.T) {
	_, x := newIndex(t)
	t.Run("the first K atoms with text, reasons and their frames", func(t *testing.T) {
		res := &Result{Groups: []Group{{Fine: 1}, {Fine: 99}}}
		s := &qstate{why: map[int][]string{4: {"bm25 #1"}}}
		x.fill(ctx, res, map[int]float64{4: 0.9, 3: 0.5, 0: 0.1}, s, 2)
		require.Len(t, res.Atoms, 2)
		assert.Equal(t, 4, res.Atoms[0].Chunk)
		assert.Equal(t, 1, res.Atoms[0].Rank)
		assert.Equal(t, []string{"bm25 #1"}, res.Atoms[0].Why)
		assert.Contains(t, res.Atoms[0].Text, "Schriftform")
		assert.Equal(t, 18, res.Atoms[0].Line)
		require.Len(t, res.Groups, 1, "a frame without an atom of the answer goes")
		assert.Equal(t, []int{1, 2}, res.Groups[0].Atoms)
	})
}

func TestIndex_fineOf(t *testing.T) {
	_, x := newIndex(t)
	t.Run("the community of most of the chunk's entities", func(t *testing.T) {
		assert.Equal(t, uint32(1), x.fineOf(3))
		assert.Equal(t, uint32(1), x.fineOf(4))
	})
	t.Run("a chunk without community entities has none", func(t *testing.T) {
		assert.Zero(t, x.fineOf(0))
	})
	t.Run("hub entities do not vote", func(t *testing.T) {
		saved := append([]bool(nil), x.hub...)
		defer copy(x.hub, saved)
		for i := range x.hub {
			x.hub[i] = true
		}
		assert.Zero(t, x.fineOf(3))
	})
}

func TestIndex_inGroup(t *testing.T) {
	_, x := newIndex(t)
	t.Run("a chunk is in the group of its community", func(t *testing.T) {
		assert.True(t, x.inGroup(3, 1))
		assert.False(t, x.inGroup(3, 2))
	})
	t.Run("no chunk is in group 0", func(t *testing.T) {
		assert.False(t, x.inGroup(0, 0))
	})
}

func TestIndex_groups(t *testing.T) {
	_, x := newIndex(t)
	t.Run("the communities of the candidates with their coarse frame", func(t *testing.T) {
		res := &Result{}
		x.groups(res, map[int]float64{3: 0.5, 4: 0.4, 0: 0.9})
		require.Len(t, res.Groups, 1)
		g := res.Groups[0]
		assert.Equal(t, uint32(1), g.Fine)
		assert.NotZero(t, g.Coarse)
		assert.Equal(t, 2, g.Size)
		assert.Contains(t, g.Members, "c:kuendigung")
		assert.Contains(t, g.CoarseMembers, "c:kuendigung")
	})
	t.Run("candidates outside every community give no frame", func(t *testing.T) {
		res := &Result{}
		x.groups(res, map[int]float64{0: 1, 1: 1})
		assert.Empty(t, res.Groups)
	})
}

func TestIndex_denseList(t *testing.T) {
	_, x := newIndex(t)
	q := fakeEmb{dim: 64}.vec("Kuendigung Schriftform")
	t.Run("the best vectors as their chunks", func(t *testing.T) {
		hs, err := x.denseList(q, "fake-bow", 2)
		require.NoError(t, err)
		require.Len(t, hs, 2)
		assert.Equal(t, 4, hs[0].Chunk)
		assert.GreaterOrEqual(t, hs[0].Score, hs[1].Score)
	})
	t.Run("an empty signature is taken as the index's", func(t *testing.T) {
		hs, err := x.denseList(q, "", 1)
		require.NoError(t, err)
		assert.Len(t, hs, 1)
	})
	t.Run("no vector gives no list", func(t *testing.T) {
		hs, err := x.denseList(nil, "fake-bow", 2)
		require.NoError(t, err)
		assert.Nil(t, hs)
	})
	t.Run("another embedder is an error", func(t *testing.T) {
		_, err := x.denseList(q, "other", 2)
		assert.ErrorContains(t, err, "vectors of")
	})
	t.Run("another length is an error", func(t *testing.T) {
		_, err := x.denseList(q[:3], "fake-bow", 2)
		assert.ErrorContains(t, err, "3 values")
	})
}
