package recall

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/siherrmann/miner/core/system"
)

// The sizes of the selection: the constants of the GPU kernels it was ported from, so the results are theirs.
const (
	hubK       = 10    // nearest neighbours whose mean similarity is the hubness of a row (cloud rows and question rows)
	hubRefs    = 2048  // reference rows the hubness of a cloud row is measured against (spread evenly over the cloud)
	streamRows = 16384 // rows the build reads at a time: the raw rows are never in memory whole
)

// cloud is the indexed point cloud of the rows of a scope, grouped into units (the atoms):
//
//	u         [n x d] halves, little endian: the centred, normalised rows, a read-only mapping of their file
//	mu        [d]     the column means the rows and every question are centred with
//	mult      [n]     rows identical to this one (the same float bits)
//	shared    [n]     an identical row lies in another unit (template rows, the "// path" head of every atom): left out of the unit scores
//	hub       [n]     hubness: the mean similarity of the row to its hubK nearest rows among hubRefs reference rows
//	bg        [n]     the score of the row against the background question
//	offs      [units+1] unit f owns rows [offs[f], offs[f+1])
//	cenH      [k x d] halves: the e-means centroids, unit-normalised: a question scores them to choose the rows it scores
//	listOff   [k+1]   the start of every cluster in listRows; listRows [n] the rows by cluster
type cloud struct {
	n, d, k                int
	u                      []byte
	mu, mult, hub, bg      []float32
	shared                 []bool
	offs, listOff, listRow []int32
	cenH                   []uint16

	file *os.File // the file of u, open while it is mapped
}

// rowSource writes the raw rows lo..hi-1 ([hi-lo x d] float32, little endian) into dst and returns the bytes written: feed.RowView.CopyRange.
type rowSource func(lo, hi int, dst []byte) int

// steps is the time every step of a build took.
type steps struct {
	center, multiplicity, hubness, background, clusters time.Duration
}

// buildCloud indexes the rows of src, d wide, of the units offs (offs[0] = 0, the last is the number of rows), and scores the background rows bg
// ([nb x d]) against them. The halves U are written to the file uPath and read from its mapping; the cloud's close releases it.
func buildCloud(ctx context.Context, d int, offs []int32, src rowSource, bg []float32, uPath string) (*cloud, steps, error) {
	var st steps
	if d < 1 || len(offs) < 2 || offs[0] != 0 || len(bg) == 0 || len(bg)%d != 0 {
		return nil, st, fmt.Errorf("recall: %d units of width %d with %d background floats: %w", len(offs)-1, d, len(bg), errInvalid)
	}
	for i := 1; i < len(offs); i++ {
		if offs[i] <= offs[i-1] {
			return nil, st, fmt.Errorf("recall: unit %d has no rows: %w", i-1, errInvalid)
		}
	}
	c := &cloud{n: int(offs[len(offs)-1]), d: d, offs: offs}
	ok := false
	defer func() {
		if !ok {
			_ = c.close() // the build already failed; its partial file is replaced by the next build
		}
	}()
	t := time.Now()
	keys, err := c.center(ctx, src, uPath)
	if err != nil {
		return nil, st, err
	}
	st.center, t = time.Since(t), time.Now()
	c.multiplicity(keys)
	st.multiplicity, t = time.Since(t), time.Now()
	c.hubness()
	st.hubness, t = time.Since(t), time.Now()
	if err := ctx.Err(); err != nil {
		return nil, st, err
	}
	q := c.newQuery(floatRows(bg, d))
	q.wholeCloud()
	q.similarity()
	c.bg = q.scores(0)
	st.background, t = time.Since(t), time.Now()
	if err := c.clusters(ctx); err != nil {
		return nil, st, err
	}
	st.clusters = time.Since(t)
	ok = true
	return c, st, nil
}

// close unmaps u and closes its file.
func (c *cloud) close() error {
	var err error
	if c.u != nil {
		err = system.Sys.Munmap(c.u)
		c.u = nil
	}
	if c.file != nil {
		err = errors.Join(err, c.file.Close())
		c.file = nil
	}
	return err
}

// row is the halves of row r.
func (c *cloud) row(r int) []byte { return c.u[2*r*c.d : 2*(r+1)*c.d] }

// floats returns the rows idx of U as floats.
func (c *cloud) floats(idx []int32) [][]float32 {
	rows := floatRows(make([]float32, len(idx)*c.d), c.d)
	parallel(len(idx), 64, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			halfRow(c.row(int(idx[i])), rows[i])
		}
	})
	return rows
}

// rowFloats decodes the raw rows of b (float32, little endian) into dst.
func rowFloats(b []byte, dst []float32) {
	b = b[:4*len(dst)]
	for j := range dst {
		dst[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*j:]))
	}
}

// norm is the factor that makes the centred row x - mu unit length; a zero row stays zero.
func norm(x, mu []float32) float32 {
	mu = mu[:len(x)]
	var nr float32
	for j, v := range x {
		c := v - mu[j]
		nr += c * c
	}
	return 1 / (float32(math.Sqrt(float64(nr))) + 1e-12)
}

// center reads the raw rows twice, streamRows at a time: the column means mu (compensated sums over all rows), then the centred, normalised
// rows as halves into the file uPath, which is then mapped as u. It returns the hash key of every raw row, for multiplicity.
func (c *cloud) center(ctx context.Context, src rowSource, uPath string) ([]uint64, error) {
	n, d := c.n, c.d
	raw := make([]byte, min(n, streamRows)*d*4)
	read := func(lo, hi int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := raw[:(hi-lo)*d*4]
		if got := src(lo, hi, b); got != len(b) {
			return nil, fmt.Errorf("recall: rows %d..%d: %d bytes, want %d: %w", lo, hi, got, len(b), errInvalid)
		}
		return b, nil
	}
	sum, comp := make([]float32, d), make([]float32, d)
	for lo := 0; lo < n; lo += streamRows {
		hi := min(n, lo+streamRows)
		b, err := read(lo, hi)
		if err != nil {
			return nil, err
		}
		parallel(d, 64, func(j0, j1 int) {
			s, cp := sum[j0:j1], comp[j0:j1]
			for r := 0; r < hi-lo; r++ {
				xb := b[4*(r*d+j0) : 4*(r*d+j1)]
				for j := range s {
					y := math.Float32frombits(binary.LittleEndian.Uint32(xb[4*j:])) - cp[j]
					t := s[j] + y
					cp[j] = (t - s[j]) - y
					s[j] = t
				}
			}
		})
	}
	c.mu = make([]float32, d)
	for j := range c.mu {
		c.mu[j] = sum[j] / float32(n)
	}
	if err := os.MkdirAll(filepath.Dir(uPath), 0o700); err != nil {
		return nil, fmt.Errorf("recall: %w", err)
	}
	// The rows are what a model read out of the project's texts: readable by the user only.
	f, err := os.OpenFile(uPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recall: %w", err)
	}
	c.file = f
	keys := make([]uint64, n)
	half := make([]byte, min(n, streamRows)*d*2)
	for lo := 0; lo < n; lo += streamRows {
		hi := min(n, lo+streamRows)
		b, err := read(lo, hi)
		if err != nil {
			return nil, err
		}
		parallel(hi-lo, 16, func(r0, r1 int) {
			x := make([]float32, d)
			for r := r0; r < r1; r++ {
				xb := b[4*r*d : 4*(r+1)*d]
				rowFloats(xb, x)
				inv := norm(x, c.mu)
				out := half[2*r*d : 2*(r+1)*d]
				for j, v := range x {
					binary.LittleEndian.PutUint16(out[2*j:], f2h((v-c.mu[j])*inv))
				}
				h := uint64(14695981039346656037)
				for j := range x {
					h ^= uint64(binary.LittleEndian.Uint32(xb[4*j:]))
					h *= 1099511628211
				}
				keys[lo+r] = h
			}
		})
		if _, err := f.WriteAt(half[:(hi-lo)*d*2], int64(lo)*int64(d)*2); err != nil {
			return nil, fmt.Errorf("recall: write the rows: %w", err)
		}
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("recall: write the rows: %w", err)
	}
	if c.u, err = system.Sys.MmapReadOnly(f, n*d*2); err != nil {
		return nil, fmt.Errorf("recall: %w", err)
	}
	return keys, nil
}

// multiplicity finds the identical rows (equal float bits, by their hash keys) and counts them (mult); a row is shared when one of its copies
// lies in another unit.
func (c *cloud) multiplicity(keys []uint64) {
	n := c.n
	unitOf := make([]int32, n)
	for f := 0; f+1 < len(c.offs); f++ {
		for r := c.offs[f]; r < c.offs[f+1]; r++ {
			unitOf[r] = int32(f)
		}
	}
	type keyed struct {
		key uint64
		row int32
	}
	order := make([]keyed, n)
	for r, k := range keys {
		order[r] = keyed{k, int32(r)}
	}
	slices.SortFunc(order, func(a, b keyed) int {
		if a.key != b.key {
			if a.key < b.key {
				return -1
			}
			return 1
		}
		return int(a.row - b.row)
	})
	c.mult, c.shared = make([]float32, n), make([]bool, n)
	for s := 0; s < n; {
		e := s + 1
		for e < n && order[e].key == order[s].key {
			e++
		}
		owner, sh := unitOf[order[s].row], false
		for t := s; t < e; t++ {
			if unitOf[order[t].row] != owner {
				sh = true
				break
			}
		}
		for t := s; t < e; t++ {
			c.mult[order[t].row], c.shared[order[t].row] = float32(e-s), sh
		}
		s = e
	}
}

// topInsert puts x into the descending top list t; the smallest falls out, and a value equal to it stays out.
func topInsert(t []float32, x float32) {
	k := len(t)
	if !(x > t[k-1]) {
		return
	}
	j := k - 1
	for j > 0 && t[j-1] < x {
		t[j] = t[j-1]
		j--
	}
	t[j] = x
}

// topMean is the mean of the finite values of a top list (0 when it has none).
func topMean(t []float32) float32 {
	var s float32
	c := 0
	for _, x := range t {
		if x > float32(math.Inf(-1)) {
			s += x
			c++
		}
	}
	if c == 0 {
		return 0
	}
	return s / float32(c)
}

// emptyTop is a top list of hubK values that holds nothing yet.
func emptyTop() []float32 {
	t := make([]float32, hubK)
	for i := range t {
		t[i] = float32(math.Inf(-1))
	}
	return t
}

// hubness is the mean similarity of every row to its hubK nearest rows among hubRefs reference rows spread evenly over the cloud (row i*n/m),
// a reference row not counted for itself.
func (c *cloud) hubness() {
	n := c.n
	m := min(hubRefs, n)
	idx := make([]int32, m)
	for i := range idx {
		idx[i] = int32(i * n / m)
	}
	refs := c.floats(idx)
	c.hub = make([]float32, n)
	parallel(n, 32, func(lo, hi int) {
		rows := floatRows(make([]float32, (hi-lo)*c.d), c.d)
		top := make([][]float32, hi-lo)
		for i := range rows {
			halfRow(c.row(lo+i), rows[i])
			top[i] = emptyTop()
		}
		dots(rows, refs, func(i, j int, v float32) {
			if int(idx[j]) != lo+i {
				topInsert(top[i], v)
			}
		})
		for i, t := range top {
			c.hub[lo+i] = topMean(t)
		}
	})
}
