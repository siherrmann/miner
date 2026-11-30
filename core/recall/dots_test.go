package recall

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRows are n rows of d deterministic floats in [-1, 1).
func testRows(seed uint64, n, d int) [][]float32 {
	r := &genRand{s: seed}
	rows := floatRows(make([]float32, n*d), d)
	for _, row := range rows {
		for j := range row {
			row[j] = r.unit()
		}
	}
	return rows
}

func TestParallel(t *testing.T) {
	t.Run("covers every item once in blocks of at most grain", func(t *testing.T) {
		var mu sync.Mutex
		seen := make([]int, 1003)
		parallel(len(seen), 10, func(lo, hi int) {
			mu.Lock()
			defer mu.Unlock()
			assert.LessOrEqual(t, hi-lo, 10)
			for i := lo; i < hi; i++ {
				seen[i]++
			}
		})
		for i, n := range seen {
			assert.Equal(t, 1, n, "item %d", i)
		}
	})

	t.Run("does nothing for no items", func(t *testing.T) {
		parallel(0, 4, func(lo, hi int) { assert.Fail(t, "called") })
	})

	t.Run("takes a grain below one as one", func(t *testing.T) {
		parallel(3, 0, func(lo, hi int) {
			assert.Equal(t, 1, hi-lo)
		})
	})
}

func TestDot(t *testing.T) {
	t.Run("sums the products in order", func(t *testing.T) {
		assert.Equal(t, float32(1*4+2*5+3*6), dot([]float32{1, 2, 3}, []float32{4, 5, 6}))
	})

	t.Run("is zero for empty rows", func(t *testing.T) {
		assert.Zero(t, dot(nil, nil))
	})

	t.Run("reads only the length of a", func(t *testing.T) {
		assert.Equal(t, float32(2), dot([]float32{1}, []float32{2, 100}))
	})
}

func TestDots(t *testing.T) {
	a, b := testRows(1, 9, 37), testRows(2, 70, 37)

	t.Run("every value is dot, bit for bit", func(t *testing.T) {
		got := make([]float32, len(a)*len(b))
		calls := 0
		dots(a, b, func(i, j int, v float32) {
			got[i*len(b)+j] = v
			calls++
		})
		require.Equal(t, len(a)*len(b), calls)
		for i := range a {
			for j := range b {
				assert.Equal(t, dot(a[i], b[j]), got[i*len(b)+j], "%d x %d", i, j)
			}
		}
	})

	t.Run("hands every row of a its rows of b in ascending order", func(t *testing.T) {
		next := make([]int, len(a))
		dots(a, b, func(i, j int, v float32) {
			assert.Equal(t, next[i], j)
			next[i]++
		})
	})

	t.Run("does nothing without rows", func(t *testing.T) {
		dots(nil, b, func(i, j int, v float32) { assert.Fail(t, "called") })
		dots(a, nil, func(i, j int, v float32) { assert.Fail(t, "called") })
	})
}

func TestDot4x4(t *testing.T) {
	t.Run("puts the sixteen dots at their offsets", func(t *testing.T) {
		a, b := testRows(3, 4, 11), testRows(4, 4, 11)
		got := map[[2]int]float32{}
		dot4x4(a, b, 8, 20, func(i, j int, v float32) { got[[2]int{i, j}] = v })
		require.Len(t, got, 16)
		for i := range a {
			for j := range b {
				assert.Equal(t, dot(a[i], b[j]), got[[2]int{8 + i, 20 + j}])
			}
		}
	})
}

func TestHalfRow(t *testing.T) {
	t.Run("reads little endian halves", func(t *testing.T) {
		dst := make([]float32, 3)
		halfRow([]byte{0x00, 0x3c, 0x00, 0xc0, 0x00, 0x00, 0xff}, dst)
		assert.Equal(t, []float32{1, -2, 0}, dst)
	})
}

func TestFloatRows(t *testing.T) {
	t.Run("cuts views of d floats", func(t *testing.T) {
		v := []float32{1, 2, 3, 4, 5, 6}
		rows := floatRows(v, 2)
		require.Len(t, rows, 3)
		assert.Equal(t, []float32{5, 6}, rows[2])
		rows[0][1] = 9
		assert.Equal(t, float32(9), v[1])
		assert.Equal(t, 2, cap(rows[0]), "a row cannot grow into the next")
	})
}

// BenchmarkDots measures the multiply-adds of the similarities at the width of the measured projects.
func BenchmarkDots(b *testing.B) {
	a, c := testRows(5, 64, 2560), testRows(6, 64, 2560)
	var sink float32
	b.ReportAllocs()
	b.SetBytes(int64(len(a) * len(c) * 2560)) // multiply-adds: the rate reads as MFMA/s
	for b.Loop() {
		dots(a, c, func(i, j int, v float32) { sink += v })
	}
	_ = sink
}
