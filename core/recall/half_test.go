package recall

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestF2h(t *testing.T) {
	for name, c := range map[string]struct {
		in   float32
		want uint16
	}{
		"one":                             {1, 0x3c00},
		"minus two":                       {-2, 0xc000},
		"zero keeps its sign":             {float32(math.Copysign(0, -1)), 0x8000},
		"the largest half":                {65504, 0x7bff},
		"too large is infinity":           {70000, 0x7c00},
		"infinity":                        {float32(math.Inf(-1)), 0xfc00},
		"nan stays a quiet nan":           {float32(math.NaN()), 0x7e00},
		"a tie rounds to even (down)":     {1 + 1.0/2048, 0x3c00},
		"a tie rounds to even (up)":       {1 + 3.0/2048, 0x3c02},
		"above a tie rounds up":           {1 + 1.0/2048 + 1.0/65536, 0x3c01},
		"the smallest subnormal":          {float32(math.Ldexp(1, -24)), 0x0001},
		"half the smallest rounds to 0":   {float32(math.Ldexp(1, -25)), 0x0000},
		"a subnormal tie rounds to even":  {float32(math.Ldexp(3, -25)), 0x0002},
		"far below the subnormals is 0":   {1e-30, 0x0000},
		"rounding up into the normals":    {float32(math.Ldexp(1023.75, -24)), 0x0400},
		"rounding up the largest to inf.": {65520, 0x7c00},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, f2h(c.in))
		})
	}
}

func TestH2f(t *testing.T) {
	t.Run("is the inverse of f2h for every finite half", func(t *testing.T) {
		for h := 0; h < 1<<16; h++ {
			if h&0x7c00 == 0x7c00 {
				continue
			}
			assert.Equal(t, uint16(h), f2h(h2f(uint16(h))), "%#04x", h)
		}
	})

	t.Run("reads subnormals, infinities and nans", func(t *testing.T) {
		assert.Equal(t, float32(math.Ldexp(1, -24)), h2f(0x0001))
		assert.Equal(t, float32(math.Inf(1)), h2f(0x7c00))
		assert.True(t, math.IsNaN(float64(h2f(0x7e00))))
		assert.Equal(t, uint32(0x80000000), math.Float32bits(h2f(0x8000)))
	})

	t.Run("is the table every read goes through", func(t *testing.T) {
		for _, h := range []uint16{0, 1, 0x3c00, 0xc000, 0x7bff, 0x8001} {
			assert.Equal(t, h2f(h), halfFloat[h])
		}
	})
}
