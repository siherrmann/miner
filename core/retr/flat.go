package retr

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"

	"github.com/siherrmann/miner/core/feed"
)

// flatIndex is the flat similarity search of the plan (W17/W22: no tree, no approximate index): every vector of the index is compared with the question, the k best are
// returned. It is plain CPU code -- a dot product per vector, the rows spread over all cores, no device and no model: the vectors are handed in from outside
// (core/feed) and the miner only compares them.
type flatIndex struct {
	n, dim int
	m      []float32 // n rows of dim values, unit length
	row    []int32   // flat row -> vector index of the index (rows of vectors that do not exist are left out)
	kMax   int
}

// newFlatIndex builds the search over n vectors of stored values (fp16, little endian, row major); have (nil: all) tells which of them exist. useDim (0 or stored: all
// values) searches only the first useDim values of every vector, renormalised to unit length (Matryoshka search: EmbeddingGemma 2 is trained so that its first 512 / 256 /
// 128 values are an embedding themselves); a query is cut the same way by FitQuery. kMax is the largest k a search may ask for.
func newFlatIndex(vec []byte, n, stored, kMax, useDim int, have []bool) (*flatIndex, error) {
	if len(vec) != n*stored*2 {
		return nil, fmt.Errorf("retr: %d vector bytes for %d x %d", len(vec), n, stored)
	}
	if have != nil && len(have) != n {
		return nil, fmt.Errorf("retr: %d presence flags for %d vectors", len(have), n)
	}
	dim := stored
	if useDim > 0 && useDim < dim {
		dim = useDim
	}
	f := &flatIndex{dim: dim}
	for i := 0; i < n; i++ {
		if have == nil || have[i] {
			f.row = append(f.row, int32(i))
		}
	}
	f.n = len(f.row)
	f.kMax = min(kMax, f.n)
	f.m = make([]float32, f.n*dim)
	for r, vi := range f.row {
		dst := f.m[r*dim : (r+1)*dim]
		src := vec[int(vi)*stored*2:]
		for i := range dst {
			dst[i] = feed.HalfToFloat32(uint16(src[2*i]) | uint16(src[2*i+1])<<8)
		}
		if dim < stored {
			unit(dst)
		}
	}
	return f, nil
}

// fitQuery cuts a query of the stored dimension to the dimension the index searches in (see NewFlat) and renormalises it; a query that already has that length is returned as it is.
func (f *flatIndex) fitQuery(q []float32) []float32 {
	if len(q) <= f.dim {
		return q
	}
	out := append([]float32(nil), q[:f.dim]...)
	unit(out)
	return out
}

// unit scales v to unit length (a zero vector stays zero).
func unit(v []float32) {
	var ss float64
	for _, x := range v {
		ss += float64(x) * float64(x)
	}
	if ss == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(ss))
	for i := range v {
		v[i] *= inv
	}
}

// search scores the query against every vector (vectors are unit length, so the dot product) and returns the k best, best first (equal scores: the lower vector first).
func (f *flatIndex) search(q []float32, k int) (topIdx []int32, topVal []float32, err error) {
	if len(q) != f.dim {
		return nil, nil, fmt.Errorf("retr: query of %d values, index of %d", len(q), f.dim)
	}
	k = min(k, f.kMax)
	if k <= 0 {
		return nil, nil, nil
	}
	hs := f.top(q, k)
	topIdx, topVal = make([]int32, len(hs)), make([]float32, len(hs))
	for i, h := range hs {
		topIdx[i], topVal[i] = f.row[h.row], h.val
	}
	return topIdx, topVal, nil
}

// hit is a row of the flat search with its score.
type hit struct {
	row int
	val float32
}

// better orders hits: higher score first, equal scores the lower row first.
func better(a, b hit) bool { return a.val > b.val || (a.val == b.val && a.row < b.row) }

// top scans all rows on all cores; every worker keeps its k best, the merge keeps the k best of those.
func (f *flatIndex) top(q []float32, k int) []hit {
	workers := min(runtime.GOMAXPROCS(0), max(1, f.n/2048))
	parts := make([][]hit, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo, hi := w*f.n/workers, (w+1)*f.n/workers
		wg.Add(1)
		go func() {
			defer wg.Done()
			parts[w] = f.scan(q, lo, hi, k)
		}()
	}
	wg.Wait()
	var all []hit
	for _, p := range parts {
		all = append(all, p...)
	}
	sort.Slice(all, func(i, j int) bool { return better(all[i], all[j]) })
	return all[:min(k, len(all))]
}

// scan returns the k best rows of [lo, hi), best first.
func (f *flatIndex) scan(q []float32, lo, hi, k int) []hit {
	best := make([]hit, 0, k+1)
	worst := float32(math.Inf(-1))
	for r := lo; r < hi; r++ {
		row := f.m[r*f.dim : (r+1)*f.dim]
		var s0, s1, s2, s3 float32
		i := 0
		for ; i+4 <= len(row); i += 4 {
			s0 += row[i] * q[i]
			s1 += row[i+1] * q[i+1]
			s2 += row[i+2] * q[i+2]
			s3 += row[i+3] * q[i+3]
		}
		for ; i < len(row); i++ {
			s0 += row[i] * q[i]
		}
		s := (s0 + s1) + (s2 + s3)
		if len(best) == k && s < worst {
			continue
		}
		h := hit{r, s}
		at := sort.Search(len(best), func(i int) bool { return better(h, best[i]) })
		if len(best) < k {
			best = append(best, hit{})
		} else if at >= k {
			continue
		}
		copy(best[at+1:], best[at:])
		best[at] = h
		if len(best) == k {
			worst = best[k-1].val
		}
	}
	return best
}

// close releases the vectors.
func (f *flatIndex) close() error {
	if f != nil {
		f.m, f.row = nil, nil
	}
	return nil
}
