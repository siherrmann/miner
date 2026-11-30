package recall

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterCount(t *testing.T) {
	for name, c := range map[string]struct{ n, want int }{
		"at least clustersMin":                  {1000, clustersMin},
		"never more than the rows":              {5, 5},
		"never fewer than one":                  {0, 1},
		"a power of two near n / clusterRows":   {75000, 256},
		"the measured size":                     {408065, 2048},
		"at most clustersMax":                   {50_000_000, clustersMax},
		"doubles above 1.5 times the rows of k": {16*clusterRows*3/2 + 1, 32},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, clusterCount(c.n))
		})
	}
}

func TestCloud_clusters(t *testing.T) {
	for _, name := range []string{"small", "large"} {
		ref := loadFixture(t, name)
		c, _ := ref.centered(t)
		require.NoError(t, c.clusters(context.Background()))
		t.Run(name+" is the reference bit for bit", func(t *testing.T) {
			assert.Equal(t, ref.fx.K, c.k)
			ref.same(t, "cenh", u16Bytes(c.cenH))
			ref.same(t, "listoff", i32Bytes(c.listOff))
			ref.same(t, "listrows", i32Bytes(c.listRow))
		})
	}

	t.Run("lists every row once", func(t *testing.T) {
		c, _ := loadFixture(t, "small").centered(t)
		require.NoError(t, c.clusters(context.Background()))
		rows := slices.Clone(c.listRow)
		slices.Sort(rows)
		for i, r := range rows {
			assert.Equal(t, int32(i), r)
		}
	})

	t.Run("stops when the context ends", func(t *testing.T) {
		c, _ := loadFixture(t, "small").centered(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		assert.ErrorIs(t, c.clusters(ctx), context.Canceled)
	})
}

func TestAssign(t *testing.T) {
	t.Run("takes the centroid of the largest x.c - |c|^2/2", func(t *testing.T) {
		cen := []float32{1, 0, 0, 1, 3, 3}
		xb := [][]float32{{1, 0.1}, {0.2, 1}, {3, 2.5}}
		assert.Equal(t, []int32{0, 1, 2}, assign(xb, cen, 3))
	})

	t.Run("takes the first of equal centroids", func(t *testing.T) {
		cen := []float32{1, 1, 1, 1}
		assert.Equal(t, []int32{0, 0}, assign([][]float32{{1, 1}, {-1, 0}}, cen, 2))
	})

	t.Run("scores the rows against the centroids as halves", func(t *testing.T) {
		// 1 + 2^-12 is 1 as a half: as halves the second centroid only has the larger norm and loses; as floats it would win (4 > both)
		cen := []float32{1, 1 + 1.0/4096}
		assert.Equal(t, []int32{0}, assign([][]float32{{4}}, cen, 2))
	})
}

func TestByCluster(t *testing.T) {
	t.Run("lists positions by cluster in their order", func(t *testing.T) {
		vals, off := byCluster([]int32{2, 0, 2, 1, 0}, 3)
		assert.Equal(t, []int32{1, 4, 3, 0, 2}, vals)
		assert.Equal(t, []int32{0, 2, 3, 5}, off)
	})

	t.Run("an empty cluster starts where the next does", func(t *testing.T) {
		_, off := byCluster([]int32{2, 2}, 3)
		assert.Equal(t, []int32{0, 0, 0, 2}, off)
	})
}

func TestEmaUpdate(t *testing.T) {
	xb := [][]float32{{1, 2}, {3, 4}}

	t.Run("moves sums and centroids toward the batch", func(t *testing.T) {
		cen, sum, cnt, last := []float32{0, 0, 7, 7}, []float32{10, 20, 1, 1}, []float32{1, 1e-12}, []float32{0, 0, 0, 0}
		emaUpdate(xb, []int32{0, 1}, []int32{0, 2, 2}, cen, sum, cnt, last, 0.5, 2, false)
		assert.Equal(t, []float32{9, 16, 0.5, 0.5}, sum)
		assert.InDeltaSlice(t, []float32{3.6, 6.4}, cen[:2], 1e-6)
		assert.Equal(t, []float32{7, 7}, cen[2:], "a cluster whose count vanished keeps its centroid")
		assert.Equal(t, []float32{0, 0, 0, 0}, last)
		assert.Equal(t, []float32{1, 1e-12}, cnt, "the counts are emaCount's")
	})

	t.Run("adds the batch to last in the last epoch", func(t *testing.T) {
		cen, sum, cnt, last := make([]float32, 4), make([]float32, 4), []float32{1, 1}, []float32{1, 1, 1, 1}
		emaUpdate(xb, []int32{1, 0}, []int32{0, 1, 2}, cen, sum, cnt, last, 0.5, 2, true)
		assert.Equal(t, []float32{4, 5, 2, 3}, last)
	})
}

func TestEmaCount(t *testing.T) {
	t.Run("moves the counts toward the batch's", func(t *testing.T) {
		cnt, lastCnt := []float32{1, 4}, []float32{0, 0}
		emaCount([]int32{0, 2, 2}, cnt, lastCnt, 0.5, 2, false)
		assert.Equal(t, []float32{2.5, 2}, cnt)
		assert.Equal(t, []float32{0, 0}, lastCnt)
	})

	t.Run("counts the batch into lastCnt in the last epoch", func(t *testing.T) {
		cnt, lastCnt := []float32{1, 4}, []float32{1, 1}
		emaCount([]int32{0, 2, 3}, cnt, lastCnt, 0.5, 2, true)
		assert.Equal(t, []float32{3, 2}, lastCnt)
	})
}

func TestRevive(t *testing.T) {
	t.Run("restarts a dead cluster next to the largest", func(t *testing.T) {
		cen, sum, cnt := []float32{1, 2, 0, 0, 5, 5}, []float32{10, 20, 0, 0, 25, 25}, []float32{10, 0.1, 5}
		revive(cen, sum, cnt, 2)
		one, two, eps, half := float32(1), float32(2), float32(1e-4), float32(5)
		assert.Equal(t, []float32{5, 5, 5}, cnt)
		assert.Equal(t, []float32{1, 2, one - eps, two + eps, 5, 5}, cen)
		assert.Equal(t, []float32{5, 10, (one - eps) * half, (two + eps) * half, 25, 25}, sum)
	})

	t.Run("leaves clusters above the floor alone", func(t *testing.T) {
		cen, sum, cnt := []float32{1, 2}, []float32{3, 4}, []float32{4, 5}
		revive(cen, sum, cnt, 1)
		assert.Equal(t, []float32{1, 2}, cen)
		assert.Equal(t, []float32{3, 4}, sum)
		assert.Equal(t, []float32{4, 5}, cnt)
	})
}

func TestShuffle(t *testing.T) {
	a, b, c := make([]int32, 100), make([]int32, 100), make([]int32, 100)
	shuffle(a, 1)
	shuffle(b, 1)
	shuffle(c, 2)

	t.Run("is a permutation", func(t *testing.T) {
		s := slices.Clone(a)
		slices.Sort(s)
		for i, v := range s {
			assert.Equal(t, int32(i), v)
		}
	})

	t.Run("is fixed by the seed", func(t *testing.T) {
		assert.Equal(t, a, b)
		assert.NotEqual(t, a, c)
	})
}
