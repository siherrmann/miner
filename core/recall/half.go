package recall

import "math"

// f2h is the IEEE half of a float, rounded to nearest, ties to even: how the cloud keeps its rows U and its centroids.
// It is the conversion of the GPU kernels the selection was ported from (mg_curves_f2h), so the halves are the same bits.
func f2h(f float32) uint16 {
	x := math.Float32bits(f)
	sign := (x >> 16) & 0x8000
	e8 := (x >> 23) & 0xff
	mant := x & 0x007fffff
	if e8 == 0xff {
		if mant != 0 {
			return uint16(sign | 0x7c00 | 0x200)
		}
		return uint16(sign | 0x7c00)
	}
	e := int(e8) - 127 + 15
	if e >= 0x1f {
		return uint16(sign | 0x7c00)
	}
	if e <= 0 {
		if e < -10 {
			return uint16(sign)
		}
		mant |= 0x00800000
		shift := uint(14 - e)
		h := mant >> shift
		rem, halfway := mant&((1<<shift)-1), uint32(1)<<(shift-1)
		if rem > halfway || (rem == halfway && h&1 != 0) {
			h++
		}
		return uint16(sign | h)
	}
	h := uint32(e)<<10 | mant>>13
	rem := mant & 0x1fff
	if rem > 0x1000 || (rem == 0x1000 && h&1 != 0) {
		h++
	}
	return uint16(sign | h)
}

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
