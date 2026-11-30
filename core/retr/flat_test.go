package retr

import (
	"math"
	"sort"
	"testing"

	"github.com/siherrmann/miner/core/feed"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fp16Rows encodes vectors as the fp16 rows of an index.
func fp16Rows(vecs [][]float32) []byte {
	var raw []byte
	for _, v := range vecs {
		for _, x := range v {
			h := feed.HalfFromFloat32(x)
			raw = append(raw, byte(h), byte(h>>8))
		}
	}
	return raw
}

// sinVecs returns n unit vectors of dim values that differ from each other.
func sinVecs(n, dim int) [][]float32 {
	vecs := make([][]float32, n)
	for i := range vecs {
		v := make([]float32, dim)
		for j := range v {
			v[j] = float32(math.Sin(float64(i*7 + j*3 + 1)))
		}
		unit(v)
		vecs[i] = v
	}
	return vecs
}

// axes returns the dim unit vectors along the axes.
func axes(dim int) [][]float32 {
	out := make([][]float32, dim)
	for i := range out {
		out[i] = make([]float32, dim)
		out[i][i] = 1
	}
	return out
}

func TestNewFlatIndex(t *testing.T) {
	t.Run("a search over the first values ranks like a brute force over those values renormalised", func(t *testing.T) {
		const n, dim, useDim = 6, 8, 4
		vecs := make([][]float32, n)
		for i := range vecs {
			v := make([]float32, dim)
			for j := range v {
				v[j] = float32(math.Sin(float64(3*i+j+1))) + 0.1*float32(j)
			}
			unit(v)
			vecs[i] = v
		}
		f, err := newFlatIndex(fp16Rows(vecs), n, dim, n, useDim, nil)
		require.NoError(t, err)
		defer f.close()
		q := make([]float32, dim)
		for j := range q {
			q[j] = float32(math.Cos(float64(j+2))) + 0.2
		}
		unit(q)
		idx, val, err := f.search(f.fitQuery(q), n)
		require.NoError(t, err)
		cutQ := append([]float32(nil), q[:useDim]...)
		unit(cutQ)
		type want struct {
			i int
			s float64
		}
		var ws []want
		for i, v := range vecs {
			c := append([]float32(nil), v[:useDim]...)
			unit(c)
			var s float64
			for j := range c {
				s += float64(c[j] * cutQ[j])
			}
			ws = append(ws, want{i, s})
		}
		sort.SliceStable(ws, func(a, b int) bool { return ws[a].s > ws[b].s })
		for r := range ws {
			assert.Equal(t, int32(ws[r].i), idx[r], "rank %d", r)
			assert.InDelta(t, ws[r].s, float64(val[r]), 2e-3, "rank %d", r)
		}
	})
	t.Run("vectors that were not handed in are not searched and the others keep their index", func(t *testing.T) {
		const n, dim = 9000, 16
		vecs := sinVecs(n, dim)
		have := make([]bool, n)
		want := 0
		for i := range have {
			have[i] = i%5 != 0
			if have[i] {
				want++
			}
		}
		f, err := newFlatIndex(fp16Rows(vecs), n, dim, 50, 0, have)
		require.NoError(t, err)
		assert.Equal(t, want, f.n)
		q := vecs[1]
		idx, val, err := f.search(q, 10)
		require.NoError(t, err)
		require.Len(t, idx, 10)
		// brute force over the vectors that exist, with the fp16-rounded values the index holds
		best := make([]float64, 0, n)
		for i, v := range vecs {
			if !have[i] {
				continue
			}
			var s float64
			for j := range v {
				s += float64(feed.HalfToFloat32(feed.HalfFromFloat32(v[j])) * q[j])
			}
			best = append(best, s)
		}
		sort.Sort(sort.Reverse(sort.Float64Slice(best)))
		for r := range idx {
			assert.True(t, have[idx[r]], "vector %d was not handed in", idx[r])
			assert.InDelta(t, best[r], float64(val[r]), 1e-4, "rank %d", r)
		}
		assert.InDelta(t, 1.0, float64(val[0]), 1e-3, "a vector is its own nearest neighbour")
	})
	t.Run("the byte count must match the vectors", func(t *testing.T) {
		_, err := newFlatIndex(make([]byte, 10), 2, 4, 2, 0, nil)
		assert.ErrorContains(t, err, "vector bytes")
	})
	t.Run("the presence flags must match the vectors", func(t *testing.T) {
		_, err := newFlatIndex(make([]byte, 16), 2, 4, 2, 0, []bool{true})
		assert.ErrorContains(t, err, "presence flags")
	})
	t.Run("kMax is at most the number of vectors", func(t *testing.T) {
		f, err := newFlatIndex(fp16Rows(axes(3)), 3, 3, 10, 0, nil)
		require.NoError(t, err)
		assert.Equal(t, 3, f.kMax)
	})
}

func TestFlatIndex_fitQuery(t *testing.T) {
	f, err := newFlatIndex(fp16Rows(axes(4)), 4, 4, 4, 2, nil)
	require.NoError(t, err)
	t.Run("a longer query is cut and renormalised", func(t *testing.T) {
		assert.InDeltaSlice(t, []float32{0.6, 0.8}, f.fitQuery([]float32{0.3, 0.4, 0.5, 0.7}), 1e-6)
	})
	t.Run("a query of the searched length is returned as it is", func(t *testing.T) {
		q := []float32{3, 4}
		assert.Equal(t, q, f.fitQuery(q))
	})
}

func TestUnit(t *testing.T) {
	t.Run("scales to unit length", func(t *testing.T) {
		v := []float32{3, 4}
		unit(v)
		assert.InDeltaSlice(t, []float32{0.6, 0.8}, v, 1e-6)
	})
	t.Run("a zero vector stays zero", func(t *testing.T) {
		v := []float32{0, 0}
		unit(v)
		assert.Equal(t, []float32{0, 0}, v)
	})
}

func TestFlatIndex_search(t *testing.T) {
	f := flatOf(axes(3), 2)
	t.Run("returns the k best, best first", func(t *testing.T) {
		idx, val, err := f.search([]float32{0.6, 0, 0.8}, 2)
		require.NoError(t, err)
		assert.Equal(t, []int32{2, 0}, idx)
		assert.Equal(t, []float32{0.8, 0.6}, val)
	})
	t.Run("k is capped at kMax", func(t *testing.T) {
		idx, _, err := f.search([]float32{1, 1, 1}, 5)
		require.NoError(t, err)
		assert.Equal(t, []int32{0, 1}, idx, "equal scores: the lower vector first")
	})
	t.Run("k zero returns nothing", func(t *testing.T) {
		idx, val, err := f.search([]float32{1, 0, 0}, 0)
		require.NoError(t, err)
		assert.Nil(t, idx)
		assert.Nil(t, val)
	})
	t.Run("a query of another length is an error", func(t *testing.T) {
		_, _, err := f.search([]float32{1, 0}, 1)
		assert.ErrorContains(t, err, "query of 2 values")
	})
}

func TestBetter(t *testing.T) {
	t.Run("a higher score is better", func(t *testing.T) {
		assert.True(t, better(hit{5, 0.9}, hit{1, 0.5}))
		assert.False(t, better(hit{1, 0.5}, hit{5, 0.9}))
	})
	t.Run("on equal scores the lower row is better", func(t *testing.T) {
		assert.True(t, better(hit{1, 0.5}, hit{2, 0.5}))
		assert.False(t, better(hit{2, 0.5}, hit{1, 0.5}))
	})
}

func TestFlatIndex_top(t *testing.T) {
	t.Run("the merge of all workers equals one scan over all rows", func(t *testing.T) {
		vecs := sinVecs(9000, 8)
		f := flatOf(vecs, 20)
		assert.Equal(t, f.scan(vecs[3], 0, f.n, 20), f.top(vecs[3], 20))
	})
	t.Run("fewer rows than k return all rows", func(t *testing.T) {
		f := flatOf(axes(2), 5)
		assert.Len(t, f.top([]float32{1, 0}, 5), 2)
	})
}

func TestFlatIndex_scan(t *testing.T) {
	f := flatOf(axes(5), 5)
	q := []float32{0.1, 0.5, 0.2, 0.4, 0.3}
	t.Run("keeps the k best of the range, best first", func(t *testing.T) {
		assert.Equal(t, []hit{{1, 0.5}, {3, 0.4}}, f.scan(q, 0, 5, 2))
	})
	t.Run("only rows of the range count", func(t *testing.T) {
		assert.Equal(t, []hit{{1, 0.5}, {2, 0.2}}, f.scan(q, 0, 3, 2))
	})
	t.Run("an empty range gives nothing", func(t *testing.T) {
		assert.Empty(t, f.scan(q, 3, 3, 2))
	})
}

func TestFlatIndex_close(t *testing.T) {
	t.Run("releases the vectors", func(t *testing.T) {
		f := flatOf(axes(2), 2)
		assert.NoError(t, f.close())
		assert.Nil(t, f.m)
	})
	t.Run("a nil search closes", func(t *testing.T) {
		var f *flatIndex
		assert.NoError(t, f.close())
	})
}

// flatOf is the search over vecs (unit length, one length) as they are, without the fp16 round trip of NewFlat.
func flatOf(vecs [][]float32, kMax int) *flatIndex {
	f := &flatIndex{n: len(vecs), kMax: min(kMax, len(vecs)), row: make([]int32, len(vecs))}
	for i, v := range vecs {
		f.dim = len(v)
		f.m = append(f.m, v...)
		f.row[i] = int32(i)
	}
	return f
}
