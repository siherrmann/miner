package feed_test

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// embedWorkspace is a workspace of n atoms at level embed with its pending atoms for the embedder sigA.
func embedWorkspace(t testing.TB, n int) (*knowledge.Workspace, []model.Atom) {
	t.Helper()
	ws := workspace(t, n, catalog.LevelEmbed)
	build(t, ws)
	pend, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigA"})
	require.NoError(t, err)
	return ws, pend
}

// hashesOf are the hashes of atoms.
func hashesOf(atoms []model.Atom) []string {
	out := make([]string, len(atoms))
	for i, a := range atoms {
		out[i] = a.Hash
	}
	return out
}

func TestGetVector(t *testing.T) {
	ws, pend := embedWorkspace(t, 2)

	t.Run("nothing stored", func(t *testing.T) {
		_, ok, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("signature and dimension of the stored vectors", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0}, {0, 1}}})
		require.NoError(t, err)
		info, ok, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "sigA", info.Sig)
		assert.Equal(t, 2, info.Dim)
		assert.NotZero(t, info.Sum)
	})
}

func TestReadVecInfo(t *testing.T) {
	ws, _ := embedWorkspace(t, 1)

	t.Run("an info that does not decode is an error", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, "feed/vec", "{") }))
		_, _, err := feed.GetVector(ctx, ws)
		assert.ErrorContains(t, err, "vector info")
	})
}

func TestCheckVecSig(t *testing.T) {
	ws, pend := embedWorkspace(t, 1)
	_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0}}})
	require.NoError(t, err)

	t.Run("a model change is an error, not a silent mix", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigB", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0}}})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("another dimension too", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0, 0}}})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("asking for another embedder's pending atoms", func(t *testing.T) {
		_, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigB"})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("the same embedder is fine", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{0, 1}}})
		assert.NoError(t, err)
	})
}

func TestResetVectors(t *testing.T) {
	ws, pend := embedWorkspace(t, 3)
	_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0}, {0, 1}, {1, 1}}})
	require.NoError(t, err)

	t.Run("every vector and the signature go", func(t *testing.T) {
		dropped, err := feed.DeleteVector(ctx, ws, nil)
		require.NoError(t, err)
		assert.Equal(t, 3, dropped)
		_, ok, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("every atom is pending again for any embedder", func(t *testing.T) {
		got, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigB"})
		require.NoError(t, err)
		assert.Len(t, got, 3)
	})
}

func TestListVector(t *testing.T) {
	ws, pend := embedWorkspace(t, 3)

	t.Run("every atom of a folder at level embed", func(t *testing.T) {
		assert.Len(t, pend, 3)
	})
	t.Run("only the atoms without a vector are pending", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:2]), Vecs: [][]float32{{1, 0}, {0, 1}}})
		require.NoError(t, err)
		got, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigA"})
		require.NoError(t, err)
		assert.Equal(t, pend[2:], got)
	})
	t.Run("the limit caps the list", func(t *testing.T) {
		ws, _ := embedWorkspace(t, 3)
		got, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigA", Limit: 1})
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})
	t.Run("level ents has entities, not vectors", func(t *testing.T) {
		ws := workspace(t, 3, catalog.LevelEnts)
		build(t, ws)
		got, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigA"})
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestCreateVector(t *testing.T) {
	ws, pend := embedWorkspace(t, 3)

	t.Run("returns how many were stored", func(t *testing.T) {
		n, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:2]), Vecs: [][]float32{{1, 0}, {0, 1}}})
		require.NoError(t, err)
		assert.Equal(t, 2, n)
	})
	t.Run("a hash for every vector", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: []string{"a", "b"}, Vecs: [][]float32{{1, 0}}})
		assert.ErrorContains(t, err, "2 hashes for 1 vectors")
	})
	t.Run("vectors need the signature of their embedder", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Hashes: []string{"a"}, Vecs: [][]float32{{1, 0}}})
		assert.ErrorContains(t, err, "signature")
	})
	t.Run("every vector of a batch has the same length", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: []string{"a", "b"}, Vecs: [][]float32{{1, 0}, {1}}})
		assert.ErrorContains(t, err, "expected 2")
	})
	t.Run("an empty batch stores nothing", func(t *testing.T) {
		n, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigZ"})
		require.NoError(t, err)
		assert.Zero(t, n)
	})
	t.Run("the fingerprint does not depend on the batching", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[2:]), Vecs: [][]float32{{1, 1}}})
		require.NoError(t, err)
		a, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		ws2, p2 := embedWorkspace(t, 3)
		_, err = feed.CreateVector(ctx, ws2, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(p2[2:]), Vecs: [][]float32{{1, 1}}})
		require.NoError(t, err)
		_, err = feed.CreateVector(ctx, ws2, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(p2[:2]), Vecs: [][]float32{{1, 0}, {0, 1}}})
		require.NoError(t, err)
		b, _, err := feed.GetVector(ctx, ws2)
		require.NoError(t, err)
		assert.Equal(t, a.Sum, b.Sum, "the same vectors give the same fingerprint, however they were stored")
	})
	t.Run("replacing a vector replaces its share of the fingerprint", func(t *testing.T) {
		before, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		_, err = feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:1]), Vecs: [][]float32{{0, 0}}})
		require.NoError(t, err)
		_, err = feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:1]), Vecs: [][]float32{{1, 0}}})
		require.NoError(t, err)
		after, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, before.Sum, after.Sum)
	})
}

// FuzzPutVectors checks that vectors an embedder hands in are stored as fp16 and read back within the row, without a panic.
func FuzzCreateVector(f *testing.F) {
	ws, _ := embedWorkspace(f, 1)
	f.Add("h", []byte{0, 0, 128, 63, 0, 0, 0, 0})
	f.Add("", []byte{})
	f.Add("h", []byte{0, 0, 192, 127, 0, 0, 128, 255})
	f.Fuzz(func(t *testing.T, hash string, raw []byte) {
		v := make([]float32, 2)
		for i := 0; i < len(v) && 4*i+4 <= len(raw); i++ {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
		}
		n, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "fuzz", Hashes: []string{hash}, Vecs: [][]float32{v}})
		if err != nil {
			return
		}
		require.Equal(t, 1, n)
		dst := make([]byte, 4)
		have, err := feed.ReadVectors(ctx, ws, []string{hash}, dst)
		require.NoError(t, err)
		require.Equal(t, []bool{true}, have)
		for i, x := range v {
			want := feed.HalfToFloat32(feed.HalfFromFloat32(x))
			got := feed.HalfToFloat32(binary.LittleEndian.Uint16(dst[2*i:]))
			if !math.IsNaN(float64(want)) {
				assert.Equal(t, want, got)
			}
		}
	})
}

func TestReadVectors(t *testing.T) {
	ws, pend := embedWorkspace(t, 2)
	hashes := append(hashesOf(pend), "unknown")

	t.Run("nothing stored: no hash has a vector", func(t *testing.T) {
		have, err := feed.ReadVectors(ctx, ws, hashes, nil)
		require.NoError(t, err)
		assert.Equal(t, []bool{false, false, false}, have)
	})
	_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:1]), Vecs: [][]float32{{1, -2}}})
	require.NoError(t, err)
	t.Run("the fp16 rows of the hashes that have one, the others left as they were", func(t *testing.T) {
		dst := make([]byte, 3*4)
		for i := range dst {
			dst[i] = 0xee
		}
		have, err := feed.ReadVectors(ctx, ws, hashes, dst)
		require.NoError(t, err)
		assert.Equal(t, []bool{true, false, false}, have)
		assert.Equal(t, uint16(0x3c00), binary.LittleEndian.Uint16(dst[0:]))
		assert.Equal(t, uint16(0xc000), binary.LittleEndian.Uint16(dst[2:]))
		assert.Equal(t, []byte{0xee, 0xee, 0xee, 0xee, 0xee, 0xee, 0xee, 0xee}, dst[4:])
	})
	t.Run("a buffer too small is an error", func(t *testing.T) {
		_, err := feed.ReadVectors(ctx, ws, hashes, make([]byte, 11))
		assert.ErrorContains(t, err, "11 bytes for 3 vectors")
	})
}

func TestDeleteVector(t *testing.T) {
	ws, pend := embedWorkspace(t, 3)
	_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:1]), Vecs: [][]float32{{1, 0}}})
	require.NoError(t, err)
	only, _, err := feed.GetVector(ctx, ws)
	require.NoError(t, err)
	_, err = feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[1:]), Vecs: [][]float32{{0, 1}, {1, 1}}})
	require.NoError(t, err)

	t.Run("the vectors not kept go, with their share of the fingerprint", func(t *testing.T) {
		n, err := feed.DeleteVector(ctx, ws, map[string]bool{pend[0].Hash: true})
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		info, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, only.Sum, info.Sum)
		got, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: "sigA"})
		require.NoError(t, err)
		assert.Equal(t, pend[1:], got)
	})
	t.Run("nothing to drop", func(t *testing.T) {
		n, err := feed.DeleteVector(ctx, ws, map[string]bool{pend[0].Hash: true})
		require.NoError(t, err)
		assert.Zero(t, n)
	})
}

func TestWriteVecInfo(t *testing.T) {
	ws, pend := embedWorkspace(t, 2)

	t.Run("the info written by a put is the info read", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0, 0}, {0, 1, 0}}})
		require.NoError(t, err)
		info, ok, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, model.VectorInfo{Sig: "sigA", Dim: 3, Sum: info.Sum}, info)
	})
	t.Run("a prune that drops nothing writes nothing", func(t *testing.T) {
		before, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		_, err = feed.DeleteVector(ctx, ws, map[string]bool{pend[0].Hash: true, pend[1].Hash: true})
		require.NoError(t, err)
		after, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	})
}

func TestRowSum(t *testing.T) {
	ws, pend := embedWorkspace(t, 2)

	t.Run("storing and pruning a vector leaves the fingerprint of nothing", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend), Vecs: [][]float32{{1, 0}, {0, 1}}})
		require.NoError(t, err)
		_, err = feed.DeleteVector(ctx, ws, map[string]bool{})
		require.NoError(t, err)
		info, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.Zero(t, info.Sum)
	})
	t.Run("the same vector of another atom has another share", func(t *testing.T) {
		_, err := feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[:1]), Vecs: [][]float32{{1, 0}}})
		require.NoError(t, err)
		a, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		_, err = feed.DeleteVector(ctx, ws, map[string]bool{})
		require.NoError(t, err)
		_, err = feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: "sigA", Hashes: hashesOf(pend[1:]), Vecs: [][]float32{{1, 0}}})
		require.NoError(t, err)
		b, _, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		assert.NotEqual(t, a.Sum, b.Sum)
	})
}

func TestHalfFromFloat32(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   float32
		want uint16
	}{
		{"one", 1, 0x3c00},
		{"minus two", -2, 0xc000},
		{"zero", 0, 0},
		{"the largest half", 65504, 0x7bff},
		{"beyond the range saturates to infinity", 1e6, 0x7c00},
		{"infinity stays infinity", float32(math.Inf(-1)), 0xfc00},
		{"NaN stays NaN", float32(math.NaN()), 0x7e00},
		{"the smallest subnormal", 5.960464477539063e-8, 0x0001},
		{"below half the smallest subnormal is zero", 1e-9, 0},
		{"a tie rounds to even", 1 + 1.0/2048, 0x3c00},
		{"rounding carries into the exponent", 2047.9999, 0x6800},
		{"zero keeps its sign", float32(math.Copysign(0, -1)), 0x8000},
		{"a tie rounds to even (up)", 1 + 3.0/2048, 0x3c02},
		{"above a tie rounds up", 1 + 1.0/2048 + 1.0/65536, 0x3c01},
		{"half the smallest subnormal rounds to zero", float32(math.Ldexp(1, -25)), 0x0000},
		{"a subnormal tie rounds to even", float32(math.Ldexp(3, -25)), 0x0002},
		{"rounding up into the normals", float32(math.Ldexp(1023.75, -24)), 0x0400},
		{"rounding up the largest to infinity", 65520, 0x7c00},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, feed.HalfFromFloat32(tc.in))
		})
	}
}

// FuzzHalfFromFloat32 checks that a converted value reads back within the precision of a half, without a panic.
func FuzzHalfFromFloat32(f *testing.F) {
	for _, x := range []float32{0, 1, -1, 0.5, 0.123, 65504, 1e-5, 1e6} {
		f.Add(x)
	}
	f.Fuzz(func(t *testing.T, x float32) {
		back := feed.HalfToFloat32(feed.HalfFromFloat32(x))
		switch a := math.Abs(float64(x)); {
		case math.IsNaN(a):
			assert.True(t, math.IsNaN(float64(back)))
		case a >= 65520: // halfway to 65536 rounds to even, which is infinity
			assert.True(t, math.IsInf(float64(back), 0))
		default:
			assert.InDelta(t, float64(x), float64(back), a*1e-3+6e-8)
		}
	})
}

func TestHalfToFloat32(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   uint16
		want float32
	}{
		{"one", 0x3c00, 1},
		{"minus two", 0xc000, -2},
		{"negative zero", 0x8000, float32(math.Copysign(0, -1))},
		{"the smallest subnormal", 0x0001, 5.960464477539063e-8},
		{"infinity", 0x7c00, float32(math.Inf(1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, math.Float32bits(tc.want), math.Float32bits(feed.HalfToFloat32(tc.in)))
		})
	}
	t.Run("NaN", func(t *testing.T) {
		assert.True(t, math.IsNaN(float64(feed.HalfToFloat32(0x7e00))))
	})
	t.Run("round trip within the precision of a half", func(t *testing.T) {
		for _, f := range []float32{0, 1, -1, 0.5, 0.123, 65504, 1e-5} {
			assert.InDelta(t, f, feed.HalfToFloat32(feed.HalfFromFloat32(f)), math.Abs(float64(f))*1e-3+1e-7, "%v", f)
		}
	})
}
