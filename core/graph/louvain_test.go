package graph

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// planted builds k cliques-ish groups of size sz with dense inner edges and a few
// weak edges between neighbouring groups.
func planted(k, sz int, seed int64) (*wGraph, []int32) {
	r := rand.New(rand.NewSource(seed))
	var a, b []int32
	var w []float64
	truth := make([]int32, k*sz)
	for g := 0; g < k; g++ {
		for i := 0; i < sz; i++ {
			truth[g*sz+i] = int32(g)
			for j := i + 1; j < sz; j++ {
				if r.Float64() < 0.6 {
					a, b, w = append(a, int32(g*sz+i)), append(b, int32(g*sz+j)), append(w, 1+r.Float64())
				}
			}
		}
		if g+1 < k {
			for n := 0; n < 3; n++ {
				a, b, w = append(a, int32(g*sz+r.Intn(sz))), append(b, int32((g+1)*sz+r.Intn(sz))), append(w, 0.2)
			}
		}
	}
	return newWGraph(k*sz, a, b, w), truth
}

// randomEdges is a graph of edges edges over n nodes in 40 communities (80% of the
// edges inside one), the shape of a large corpus.
func randomEdges(edges int) (n int, a, b []int32, w []float64) {
	n = edges / 12 // average degree 24
	r := rand.New(rand.NewSource(7))
	comm := 40
	for len(a) < edges {
		i, j := r.Intn(n), r.Intn(n)
		if r.Float64() < 0.8 {
			j = (i/(n/comm))*(n/comm) + r.Intn(n/comm)
		}
		if i == j || j >= n {
			continue
		}
		a, b, w = append(a, int32(i)), append(b, int32(j)), append(w, 1+r.Float64())
	}
	return n, a, b, w
}

// pairAgreement is the share of node pairs in the same/different community in both labellings.
func pairAgreement(x, y []int32) float64 {
	n, agree, total := len(x), 0, 0
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			total++
			if (x[i] == x[j]) == (y[i] == y[j]) {
				agree++
			}
		}
	}
	return float64(agree) / float64(total)
}

// labels counts the distinct labels.
func labels(l []int32) int {
	m := map[int32]bool{}
	for _, c := range l {
		m[c] = true
	}
	return len(m)
}

// triangle is two nodes joined strongly and a third hanging on by a weak edge.
func triangle() *wGraph {
	return newWGraph(3, []int32{0, 1}, []int32{1, 2}, []float64{2, 1})
}

func TestNewWGraph(t *testing.T) {
	t.Run("every edge is in the row of both ends", func(t *testing.T) {
		g := triangle()
		assert.Equal(t, []int{0, 1, 3, 4}, g.Off)
		assert.Equal(t, []int32{1, 0, 2, 1}, g.Adj)
		assert.Equal(t, []float64{2, 2, 1, 1}, g.W)
	})
	t.Run("the degrees and twice the total weight", func(t *testing.T) {
		g := triangle()
		assert.Equal(t, []float64{2, 3, 1}, g.K)
		assert.Equal(t, 6.0, g.M2)
	})
	t.Run("a graph without edges", func(t *testing.T) {
		g := newWGraph(2, nil, nil, nil)
		assert.Equal(t, 2, g.N)
		assert.Zero(t, g.M2)
	})
}

func TestWGraph_modularity(t *testing.T) {
	t.Run("one community of everything is zero", func(t *testing.T) {
		assert.InDelta(t, 0, triangle().modularity([]int32{0, 0, 0}, 1), 1e-12)
	})
	t.Run("the planted groups score high", func(t *testing.T) {
		g, truth := planted(6, 15, 1)
		assert.Greater(t, g.modularity(truth, 1), 0.6)
	})
	t.Run("singletons score below zero", func(t *testing.T) {
		assert.Less(t, triangle().modularity([]int32{0, 1, 2}, 1), 0.0)
	})
	t.Run("a graph without weight is zero", func(t *testing.T) {
		assert.Zero(t, newWGraph(2, nil, nil, nil).modularity([]int32{0, 1}, 1))
	})
}

func TestLouvain(t *testing.T) {
	t.Run("recovers planted groups deterministically", func(t *testing.T) {
		g, truth := planted(6, 15, 1)
		lab := louvain(g, 1.0, nil, nil)
		assert.GreaterOrEqual(t, pairAgreement(lab, truth), 0.98)
		assert.Greater(t, g.modularity(lab, 1), 0.6)
		assert.Equal(t, lab, louvain(g, 1.0, nil, nil))
		assert.LessOrEqual(t, labels(louvain(g, 0.2, nil, nil)), labels(lab), "a lower resolution gives no more communities")
	})
	t.Run("a warm start keeps the partition and pulls back a misplaced active node", func(t *testing.T) {
		g, truth := planted(8, 12, 2)
		lab := louvain(g, 1.0, nil, nil)
		again := louvain(g, 1.0, lab, make([]bool, g.N))
		assert.GreaterOrEqual(t, pairAgreement(again, lab), 0.999, "nothing active: nothing moves")
		init := append([]int32(nil), lab...)
		victim := 5
		init[victim] = lab[60]
		active := make([]bool, g.N)
		active[victim] = true
		fixed := louvain(g, 1.0, init, active)
		assert.Equal(t, fixed[victim] == fixed[0], truth[victim] == truth[0])
		assert.GreaterOrEqual(t, pairAgreement(fixed, truth), 0.98)
	})
	t.Run("an empty graph has no labels", func(t *testing.T) {
		assert.Nil(t, louvain(newWGraph(0, nil, nil, nil), 1, nil, nil))
	})
	t.Run("isolated nodes are labelled each", func(t *testing.T) {
		assert.Len(t, louvain(newWGraph(3, nil, nil, nil), 1, nil, nil), 3)
	})
	t.Run("two joined nodes are one community", func(t *testing.T) {
		lab := louvain(newWGraph(2, []int32{0}, []int32{1}, []float64{1}), 1, nil, nil)
		assert.Equal(t, lab[0], lab[1])
	})
	t.Run("a few thousand nodes keep the quality", func(t *testing.T) {
		g, truth := planted(40, 50, 3)
		lab := louvain(g, 1.0, nil, nil)
		require.Equal(t, len(truth), len(lab))
		assert.GreaterOrEqual(t, pairAgreement(lab[:400], truth[:400]), 0.97)
	})
}

func BenchmarkLouvain(b *testing.B) {
	for _, edges := range []int{100_000, 1_000_000} {
		n, ea, eb, ew := randomEdges(edges)
		g := newWGraph(n, ea, eb, ew)
		for _, gamma := range []float64{1.0, 0.5} {
			b.Run(fmtBench(edges, gamma), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					louvain(g, gamma, nil, nil)
				}
			})
		}
	}
}

func TestDensify(t *testing.T) {
	t.Run("renumbers in order of first appearance", func(t *testing.T) {
		assert.Equal(t, []int32{0, 1, 0, 2}, densify([]int32{7, 3, 7, 1 << 30}))
	})
	t.Run("an empty labelling", func(t *testing.T) {
		assert.Empty(t, densify(nil))
	})
}

func TestLocalMove(t *testing.T) {
	t.Run("from singletons the strongly joined nodes come together", func(t *testing.T) {
		comm, moved := localMove(triangle(), 1, nil, nil)
		assert.True(t, moved)
		assert.Equal(t, comm[0], comm[1])
	})
	t.Run("an inactive start moves nothing", func(t *testing.T) {
		start := []int32{0, 1, 2}
		comm, moved := localMove(triangle(), 1, start, make([]bool, 3))
		assert.False(t, moved)
		assert.Equal(t, start, comm)
	})
}

func TestAggregate(t *testing.T) {
	t.Run("communities become nodes with their inner weight as self loop", func(t *testing.T) {
		g := aggregate(triangle(), []int32{0, 0, 1}, 2)
		assert.Equal(t, 2, g.N)
		assert.Equal(t, []float64{2, 0}, g.Self)
		assert.Equal(t, []int32{1, 0}, g.Adj)
		assert.Equal(t, []float64{1, 1}, g.W)
		assert.Equal(t, []float64{5, 1}, g.K)
		assert.Equal(t, triangle().M2, g.M2, "the total weight is kept")
	})
	t.Run("the modularity of the aggregate is the one of the labelling", func(t *testing.T) {
		g, truth := planted(4, 10, 5)
		comm := densify(truth)
		agg := aggregate(g, comm, labels(comm))
		self := make([]int32, agg.N)
		for i := range self {
			self[i] = int32(i)
		}
		assert.InDelta(t, g.modularity(comm, 1), agg.modularity(self, 1), 1e-9)
	})
}

// fmtBench names a benchmark case.
func fmtBench(edges int, gamma float64) string {
	return fmt.Sprintf("%d edges gamma %.1f", edges, gamma)
}
