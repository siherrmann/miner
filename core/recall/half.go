package recall

import "math"

// h2f is the float of a half (exact).
func h2f(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	e := uint32(h>>10) & 0x1f
	mant := uint32(h) & 0x3ff
	var x uint32
	switch {
	case e == 0 && mant == 0:
		x = sign
	case e == 0:
		s := 0
		for mant&0x400 == 0 {
			mant <<= 1
			s++
		}
		x = sign | uint32(113-s)<<23 | (mant&0x3ff)<<13
	case e == 0x1f:
		x = sign | 0x7f800000 | mant<<13
	default:
		x = sign | (e+112)<<23 | mant<<13
	}
	return math.Float32frombits(x)
}

// halfFloat is the float of every half: every read of U goes through it. Built once, never written after.
var halfFloat = func() *[1 << 16]float32 {
	var t [1 << 16]float32
	for i := range t {
		t[i] = h2f(uint16(i))
	}
	return &t
}()
