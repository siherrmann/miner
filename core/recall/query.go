package recall

import (
	"math"
	"slices"
)

// The rows a question scores: the e-means clusters closest to it until their rows reach probeShare of the cloud, at least probeMin rows.
const (
	probeShare = 0.2
	probeMin   = 65536
)

// The flags of scores.
const (
	scoreContrast = 1 // subtract the background question's score of the row
	scoreCSLS     = 2 // subtract the mean hubness of the question row and the cloud row (cross-domain similarity local scaling)
)

// query is one question against a cloud, step by step (the selection has one path, baseline/Curves-report.md, Nachtrag 54 and 56): the
// clusters closest to the question are chosen until their rows reach budget; on those rows the similarity of every question row, corrected
// for hubness (CSLS: minus half the hubness of the question row and of the cloud row), the background question's score subtracted, and per
// unit the mean of its 3 best rows (rows shared with other units left out); the k best units are the selection.
//
//	q     [nq x d] the centred, normalised question rows
//	rows  [m]      the rows scored (the rows of the chosen clusters, cluster by cluster)
//	s     [nq x m] the similarity of question row x row scored
//	rq    [nq]     the hubness of every question row: the mean of its hubK best similarities
type query struct {
	c    *cloud
	q    [][]float32
	rows []int32
	s    []float32
	rq   []float32
}

// newQuery centres and normalises the raw question rows.
func (c *cloud) newQuery(raw [][]float32) *query {
	q := &query{c: c, q: floatRows(make([]float32, len(raw)*c.d), c.d)}
	for i, x := range raw {
		inv := norm(x, c.mu)
		for j, v := range x {
			q.q[i][j] = (v - c.mu[j]) * inv
		}
	}
	return q
}

// budget is the number of rows a question scores: probeShare of the cloud, at least probeMin, at most all.
func (c *cloud) budget() int {
	return min(c.n, max(int(math.Ceil(probeShare*float64(c.n))), probeMin))
}

// centroids are the floats of the centroid halves.
func (c *cloud) centroids() [][]float32 {
	cen := floatRows(make([]float32, len(c.cenH)), c.d)
	for j, r := range cen {
		for col := range r {
			r[col] = halfFloat[c.cenH[j*c.d+col]]
		}
	}
	return cen
}

// preselect chooses the rows the question scores: the best similarity of a question row to every centroid, the centroids best first (of
// equal ones the first), and their rows taken cluster by cluster until budget is reached.
func (q *query) preselect() {
	c := q.c
	cs := make([]float32, c.k)
	for j := range cs {
		cs[j] = float32(math.Inf(-1))
	}
	// the question rows in order for every centroid: the best of equal values is the first, as the reference keeps it
	dots(c.centroids(), q.q, func(j, _ int, v float32) {
		if v > cs[j] {
			cs[j] = v
		}
	})
	order := make([]int, c.k)
	for j := range order {
		order[j] = j
	}
	key := func(j int) uint64 { return uint64(^ord(cs[j]))<<32 | uint64(j) } // #nosec G115 -- j is a cluster index, 0 <= j < c.k
	slices.SortFunc(order, func(a, b int) int {
		if key(a) < key(b) {
			return -1
		}
		return 1
	})
	budget := c.budget()
	q.rows = make([]int32, 0, budget+clusterRows)
	for _, j := range order {
		if len(q.rows) >= budget {
			break
		}
		q.rows = append(q.rows, c.listRow[c.listOff[j]:c.listOff[j+1]]...)
	}
}

// ord is a uint32 whose unsigned order is the order of the float.
func ord(x float32) uint32 {
	u := math.Float32bits(x)
	if u&0x80000000 != 0 {
		return ^u
	}
	return u | 0x80000000
}

// wholeCloud makes the question score every row (the background question).
func (q *query) wholeCloud() {
	q.rows = make([]int32, q.c.n)
	for r := range q.rows {
		q.rows[r] = int32(r)
	}
}

// similarity is s[q][i] = q[q] . U[rows[i]] for the rows scored.
func (q *query) similarity() {
	m := len(q.rows)
	q.s = make([]float32, len(q.q)*m)
	parallel(m, 64, func(lo, hi int) {
		rows := floatRows(make([]float32, (hi-lo)*q.c.d), q.c.d)
		for i, r := range q.rows[lo:hi] {
			halfRow(q.c.row(int(r)), rows[i])
		}
		dots(rows, q.q, func(i, qi int, v float32) { q.s[qi*m+lo+i] = v })
	})
}

// questionHubness is rq[q], the mean of the hubK highest similarities of question row q among the rows scored (where its nearest rows lie).
func (q *query) questionHubness() {
	m := len(q.rows)
	q.rq = make([]float32, len(q.q))
	parallel(len(q.q), 1, func(lo, hi int) {
		for qi := lo; qi < hi; qi++ {
			t := emptyTop()
			for _, x := range q.s[qi*m : (qi+1)*m] {
				topInsert(t, x)
			}
			q.rq[qi] = topMean(t)
		}
	})
}

// scores is the score of every row: for the rows scored the best similarity of a question row, with the flags corrected for hubness (scoreCSLS)
// and the background score subtracted (scoreContrast); every other row is -inf. Without flags it is the plain best similarity (the background
// question itself).
func (q *query) scores(flags int) []float32 {
	c := q.c
	m := len(q.rows)
	z := make([]float32, c.n)
	for r := range z {
		z[r] = float32(math.Inf(-1))
	}
	csls := flags&scoreCSLS != 0
	parallel(m, 256, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			r := int(q.rows[i])
			var hr float32
			if csls {
				hr = c.hub[r]
			}
			b := float32(math.Inf(-1))
			for qi := range q.q {
				v := q.s[qi*m+i]
				if csls {
					v -= 0.5 * (q.rq[qi] + hr)
				}
				if v > b {
					b = v
				}
			}
			if flags&scoreContrast != 0 {
				b -= c.bg[r]
			}
			z[r] = b
		}
	})
	return z
}

// unitScores is the score of every unit: the mean of its 3 highest row scores z, the rows shared with other units left out (-inf for a unit of
// shared rows only).
func (c *cloud) unitScores(z []float32) []float32 {
	ninf := float32(math.Inf(-1))
	us := make([]float32, len(c.offs)-1)
	for f := range us {
		t0, t1, t2, cnt := ninf, ninf, ninf, 0
		for r := c.offs[f]; r < c.offs[f+1]; r++ {
			if c.shared[r] {
				continue
			}
			v := z[r]
			cnt++
			switch {
			case v > t0:
				t2, t1, t0 = t1, t0, v
			case v > t1:
				t2, t1 = t1, v
			case v > t2:
				t2 = v
			}
		}
		if cnt == 0 {
			us[f] = ninf
			continue
		}
		k := min(3, cnt)
		s := t0
		if k > 1 {
			s += t1
		}
		if k > 2 {
			s += t2
		}
		us[f] = s / float32(k)
	}
	return us
}

// selectUnits is the k best units, best first: of equal scores the first unit; k beyond the number of units are -1.
func selectUnits(us []float32, k int) []int32 {
	taken := make([]bool, len(us))
	sel := make([]int32, k)
	for i := range sel {
		sel[i] = -1
	}
	for t := 0; t < min(k, len(us)); t++ {
		idx := -1
		var best float32
		for i, x := range us {
			if !taken[i] && (idx < 0 || x > best) {
				best, idx = x, i
			}
		}
		sel[t] = int32(idx)
		if idx >= 0 {
			taken[idx] = true
		}
	}
	return sel
}
