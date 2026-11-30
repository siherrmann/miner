package recall

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixtureQuestion is one question of a fixture case with the steps up to after run on the port's cloud.
type fixtureQuestion struct {
	ref    *reference
	i      int
	q      *query
	prefix string // of the reference's arrays of the question
}

// fixtureQuestions are the questions of both fixture cases, the steps of upTo run (in the order of a search).
func fixtureQuestions(t testing.TB, upTo int) []fixtureQuestion {
	t.Helper()
	var out []fixtureQuestion
	for _, name := range []string{"small", "large"} {
		ref := loadReference(t, name)
		for i, raw := range ref.in.questions {
			q := ref.cloud.newQuery(floatRows(raw, ref.in.d))
			for _, step := range []func(){q.preselect, q.similarity, q.questionHubness}[:upTo] {
				step()
			}
			out = append(out, fixtureQuestion{ref: ref, i: i, q: q, prefix: fmt.Sprintf("q%d/", i)})
		}
	}
	return out
}

// name is the subtest name of the question.
func (f fixtureQuestion) name() string {
	return fmt.Sprintf("%s question %d is the reference bit for bit", f.ref.spec.name, f.i)
}

func TestCloud_newQuery(t *testing.T) {
	for _, f := range fixtureQuestions(t, 0) {
		t.Run(f.name(), func(t *testing.T) {
			var q []float32
			for _, r := range f.q.q {
				q = append(q, r...)
			}
			f.ref.same(t, f.prefix+"q", f32Bytes(q))
		})
	}
}

func TestCloud_budget(t *testing.T) {
	for name, c := range map[string]struct{ n, want int }{
		"a small cloud is scored whole": {1000, 1000},
		"at least probeMin":             {100000, probeMin},
		"probeShare of a large cloud":   {408065, 81613},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, (&cloud{n: c.n}).budget())
		})
	}
}

func TestCloud_centroids(t *testing.T) {
	t.Run("are the floats of the halves", func(t *testing.T) {
		c := &cloud{d: 2, k: 2, cenH: []uint16{0x3c00, 0, 0xc000, 0x3800}}
		assert.Equal(t, [][]float32{{1, 0}, {-2, 0.5}}, c.centroids())
	})
}

func TestQuery_preselect(t *testing.T) {
	for _, f := range fixtureQuestions(t, 1) {
		t.Run(f.name(), func(t *testing.T) {
			assert.Equal(t, f.ref.fx.M[f.i], len(f.q.rows))
			f.ref.same(t, f.prefix+"cand", i32Bytes(f.q.rows))
		})
	}

	t.Run("takes the best clusters until the budget is reached", func(t *testing.T) {
		c := &cloud{n: 70000, d: 1, k: 3, cenH: []uint16{0x3c00, 0xbc00, 0x3800}, listOff: []int32{0, 40000, 42000, 70000}, listRow: make([]int32, 70000)}
		for i := range c.listRow {
			c.listRow[i] = int32(i)
		}
		q := &query{c: c, q: [][]float32{{1}}}
		q.preselect()
		require.Len(t, q.rows, 68000, "cluster 0 (best) and cluster 2 (second) reach the budget of 65536 rows together, cluster 1 is left out")
		assert.Equal(t, int32(0), q.rows[0])
		assert.Equal(t, int32(42000), q.rows[40000])
	})
}

func TestOrd(t *testing.T) {
	t.Run("orders like the floats", func(t *testing.T) {
		xs := []float32{float32(math.Inf(-1)), -2, -0.5, 0, 0.25, 3, float32(math.Inf(1))}
		for i := 1; i < len(xs); i++ {
			assert.Less(t, ord(xs[i-1]), ord(xs[i]), "%v < %v", xs[i-1], xs[i])
		}
	})
}

func TestQuery_wholeCloud(t *testing.T) {
	t.Run("scores every row in order", func(t *testing.T) {
		q := &query{c: &cloud{n: 4}}
		q.wholeCloud()
		assert.Equal(t, []int32{0, 1, 2, 3}, q.rows)
	})
}

func TestQuery_similarity(t *testing.T) {
	for _, f := range fixtureQuestions(t, 2) {
		t.Run(f.name(), func(t *testing.T) {
			f.ref.same(t, f.prefix+"s", f32Bytes(f.q.s))
		})
	}
}

func TestQuery_questionHubness(t *testing.T) {
	for _, f := range fixtureQuestions(t, 3) {
		t.Run(f.name(), func(t *testing.T) {
			f.ref.same(t, f.prefix+"rq", f32Bytes(f.q.rq))
		})
	}
}

func TestQuery_scores(t *testing.T) {
	for _, f := range fixtureQuestions(t, 3) {
		t.Run(f.name(), func(t *testing.T) {
			f.ref.same(t, f.prefix+"z", f32Bytes(f.q.scores(scoreContrast|scoreCSLS)))
		})
	}

	c := &cloud{n: 3, hub: []float32{0.2, 0.4, 0}, bg: []float32{0.1, 0.3, 0}}
	q := &query{c: c, q: [][]float32{{0}, {0}}, rows: []int32{1, 0}, s: []float32{0.9, 0.5, 0.6, 0.8}, rq: []float32{0.2, 0.6}}

	t.Run("without flags is the best similarity, -inf for the rows not scored", func(t *testing.T) {
		assert.Equal(t, []float32{0.8, 0.9, float32(math.Inf(-1))}, q.scores(0))
	})

	t.Run("subtracts the hubness and the background", func(t *testing.T) {
		z := q.scores(scoreContrast | scoreCSLS)
		assert.InDelta(t, 0.8-0.5*(0.6+0.2)-0.1, z[0], 1e-6)
		assert.InDelta(t, 0.9-0.5*(0.2+0.4)-0.3, z[1], 1e-6)
	})
}

func TestCloud_unitScores(t *testing.T) {
	for _, f := range fixtureQuestions(t, 3) {
		t.Run(f.name(), func(t *testing.T) {
			f.ref.same(t, f.prefix+"us", f32Bytes(f.ref.cloud.unitScores(f.q.scores(scoreContrast|scoreCSLS))))
		})
	}

	ninf := float32(math.Inf(-1))
	c := &cloud{offs: []int32{0, 5, 7, 9}, shared: []bool{false, true, false, false, false, false, false, true, true}}

	t.Run("is the mean of the 3 best rows, shared rows left out", func(t *testing.T) {
		us := c.unitScores([]float32{1, 9, 4, 2, 3, 5, ninf, 0, 0})
		assert.Equal(t, float32(3), us[0])
	})

	t.Run("averages fewer rows when a unit has fewer", func(t *testing.T) {
		assert.Equal(t, ninf, c.unitScores([]float32{1, 9, 4, 2, 3, 5, ninf, 0, 0})[1], "a row not scored counts as -inf")
		assert.Equal(t, float32(2), c.unitScores([]float32{1, 9, 4, 2, 3, 2, 2, 0, 0})[1])
	})

	t.Run("is -inf for a unit of shared rows only", func(t *testing.T) {
		assert.Equal(t, ninf, c.unitScores(make([]float32, 9))[2])
	})
}

func TestSelectUnits(t *testing.T) {
	for _, f := range fixtureQuestions(t, 3) {
		t.Run(f.name(), func(t *testing.T) {
			us := f.ref.cloud.unitScores(f.q.scores(scoreContrast | scoreCSLS))
			f.ref.same(t, f.prefix+"sel", i32Bytes(selectUnits(us, max(f.ref.in.ks[f.i], 1))))
		})
	}

	t.Run("best first, of equal scores the first", func(t *testing.T) {
		assert.Equal(t, []int32{2, 0, 3}, selectUnits([]float32{1, 0, 5, 1}, 3))
	})

	t.Run("k beyond the units are -1", func(t *testing.T) {
		assert.Equal(t, []int32{1, 0, -1}, selectUnits([]float32{1, 2}, 3))
	})

	t.Run("takes units of -inf last", func(t *testing.T) {
		ninf := float32(math.Inf(-1))
		assert.Equal(t, []int32{1, 0, 2}, selectUnits([]float32{ninf, 0, ninf}, 3))
	})
}
