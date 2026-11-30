package recall

import (
	"math"
	"testing"

	"github.com/siherrmann/miner/core/feed"
	"github.com/stretchr/testify/assert"
)

func TestH2f(t *testing.T) {
	t.Run("is the inverse of feed.HalfFromFloat32 for every finite half", func(t *testing.T) {
		for h := 0; h < 1<<16; h++ {
			if h&0x7c00 == 0x7c00 {
				continue
			}
			assert.Equal(t, uint16(h), feed.HalfFromFloat32(h2f(uint16(h))), "%#04x", h)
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
