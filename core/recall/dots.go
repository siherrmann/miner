package recall

import (
	"encoding/binary"
	"runtime"
	"sync"
	"sync/atomic"
)

// dotTile is the number of rows of b one pass of dots keeps in the cache while every row of a is scored against them.
const dotTile = 64

// parallel runs fn on the blocks [lo, hi) of at most grain items of [0, n) on up to GOMAXPROCS goroutines, which take the next block when
// they are done with one, and returns when every block is done. What fn computes for one item must not depend on another item, so the result
// does not depend on which goroutine took which block.
func parallel(n, grain int, fn func(lo, hi int)) {
	if n <= 0 {
		return
	}
	grain = max(grain, 1)
	blocks := (n + grain - 1) / grain
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), blocks) {
		wg.Go(func() {
			for {
				b := int(next.Add(1)) - 1
				if b >= blocks {
					return
				}
				lo := b * grain
				fn(lo, min(n, lo+grain))
			}
		})
	}
	wg.Wait()
}

// dot is the sum of a[j] * b[j] over j = 0..len(a)-1, in that order from zero: how every similarity of the selection is summed, so a value is
// the same bits wherever it is computed.
func dot(a, b []float32) float32 {
	b = b[:len(a)]
	var v float32
	for j, x := range a {
		v += x * b[j]
	}
	return v
}

// dots calls put(i, j, dot(a[i], b[j])) for every row i of a and j of b (rows of one length). For one i the j come in ascending order: the top
// lists and arg maxes of the callers keep the first of equal values, as the reference does. Four rows of a and four of b are summed together,
// sixteen independent sums that keep the pipelines of the processor busy, each in its own order (dot).
func dots(a, b [][]float32, put func(i, j int, v float32)) {
	for t0 := 0; t0 < len(b); t0 += dotTile {
		t1 := min(len(b), t0+dotTile)
		i := 0
		for ; i+4 <= len(a); i += 4 {
			j := t0
			for ; j+4 <= t1; j += 4 {
				dot4x4(a[i:i+4], b[j:j+4], i, j, put)
			}
			for ; j < t1; j++ {
				for ii := i; ii < i+4; ii++ {
					put(ii, j, dot(a[ii], b[j]))
				}
			}
		}
		for ; i < len(a); i++ {
			for j := t0; j < t1; j++ {
				put(i, j, dot(a[i], b[j]))
			}
		}
	}
}

// dot4x4 is dots of four rows of a (the first is row i) and four rows of b (the first is row j).
func dot4x4(a, b [][]float32, i, j int, put func(i, j int, v float32)) {
	a0 := a[0]
	n := len(a0)
	a1, a2, a3 := a[1][:n], a[2][:n], a[3][:n]
	b0, b1, b2, b3 := b[0][:n], b[1][:n], b[2][:n], b[3][:n]
	var s00, s01, s02, s03, s10, s11, s12, s13, s20, s21, s22, s23, s30, s31, s32, s33 float32
	for k, x0 := range a0 {
		x1, x2, x3 := a1[k], a2[k], a3[k]
		y0, y1, y2, y3 := b0[k], b1[k], b2[k], b3[k]
		s00 += x0 * y0
		s01 += x0 * y1
		s02 += x0 * y2
		s03 += x0 * y3
		s10 += x1 * y0
		s11 += x1 * y1
		s12 += x1 * y2
		s13 += x1 * y3
		s20 += x2 * y0
		s21 += x2 * y1
		s22 += x2 * y2
		s23 += x2 * y3
		s30 += x3 * y0
		s31 += x3 * y1
		s32 += x3 * y2
		s33 += x3 * y3
	}
	for r, s := range [4][4]float32{{s00, s01, s02, s03}, {s10, s11, s12, s13}, {s20, s21, s22, s23}, {s30, s31, s32, s33}} {
		for c, v := range s {
			put(i+r, j+c, v)
		}
	}
}

// halfRow writes the floats of the halves h (little endian, one row) into dst.
func halfRow(h []byte, dst []float32) {
	h = h[:2*len(dst)]
	for j := range dst {
		dst[j] = halfFloat[binary.LittleEndian.Uint16(h[2*j:])]
	}
}

// floatRows cuts v into rows of d floats (views, no copy).
func floatRows(v []float32, d int) [][]float32 {
	rows := make([][]float32, len(v)/d)
	for i := range rows {
		rows[i] = v[i*d : (i+1)*d : (i+1)*d]
	}
	return rows
}
