package recall

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reference fixtures testdata/curves_<case>_<arch>.gob.gz were produced by modelrunner's knowledge/curves (cloud.go, clusters.go, query.go
// as of 2026-11-29) on gpuer's CPU backend (platform/cpu/math/kernels_curves.go): a throwaway program generated the inputs with genSpecs and
// generate below (copied verbatim), built the cloud with curves.NewCloudFromBytes and SetBackground, ran every question step by step
// (NewQuery, Preselect, Similarity, QuestionHubness, Scores, UnitScores, Select) and wrote every buffer it read back from the device: whole
// when it is at most 64 KiB, else its SHA-256. The reference rounds as the Go compiler of its architecture compiles it -- arm64 fuses a
// multiply and an add into one rounding, amd64 does not -- so its values differ in the last bits between the two (and from that, the rows it
// clusters together); it ran on both: arm64 natively, amd64 (GOAMD64=v1) in a linux/amd64 container. The port is compared with the
// reference of the architecture it runs on, bit for bit.

// genRand is the generator of the fixture inputs: splitmix64.
type genRand struct{ s uint64 }

func (r *genRand) next() uint64 {
	r.s += 0x9E3779B97F4A7C15
	z := r.s
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (r *genRand) unit() float32 { return float32(int64(r.next()>>40)-(1<<23)) / (1 << 23) }

type genQuestion struct{ rows, topic, k int } // topic -1: row r near topic r % topics; -2: the row of the same units

type genSpec struct {
	name          string
	seed          uint64
	d, topics     int
	sizes         []int
	same          int // the first same units hold one identical row only
	template, dup func(f int) bool
	bg            int
	questions     []genQuestion
}

type genInputs struct {
	d         int
	rows      []float32
	tokens    []int32
	offs      []int
	bg        []float32
	questions [][]float32
	ks        []int
}

func genSpecs() []genSpec {
	small := genSpec{name: "small", seed: 11, d: 16, topics: 4, bg: 3,
		template:  func(f int) bool { return f == 0 || f == 1 || f == 3 },
		dup:       func(f int) bool { return f == 5 },
		questions: []genQuestion{{4, 2, 3}, {1, 1, 20}, {6, -1, 8}}}
	for f := 0; f < 8; f++ {
		small.sizes = append(small.sizes, 30+7*f)
	}
	large := genSpec{name: "large", seed: 23, d: 32, topics: 24, same: 20, bg: 4,
		template:  func(f int) bool { return true },
		dup:       func(f int) bool { return f%7 == 0 },
		questions: []genQuestion{{5, 3, 10}, {40, -1, 25}, {1, -2, 5}, {3, 7, 600}}}
	for f := 0; f < large.same; f++ {
		large.sizes = append(large.sizes, 150)
	}
	for f, left := large.same, 75000-150*large.same; left > 0; f++ {
		s := min(left, 90+(f*37)%110)
		large.sizes = append(large.sizes, s)
		left -= s
	}
	return []genSpec{small, large}
}

func generate(s genSpec) genInputs {
	r := &genRand{s: s.seed}
	d := s.d
	vec := func() []float32 {
		v := make([]float32, d)
		for j := range v {
			v[j] = r.unit()
		}
		return v
	}
	near := func(t []float32) []float32 {
		v := make([]float32, d)
		for j := range v {
			v[j] = t[j] + 0.25*r.unit()
		}
		return v
	}
	topics := make([][]float32, s.topics)
	for i := range topics {
		topics[i] = vec()
	}
	template, same := vec(), vec()
	in := genInputs{d: d, offs: []int{0}}
	for f, size := range s.sizes {
		t := topics[(f*5)%s.topics]
		var prev []float32
		for row := 0; row < size; row++ {
			var v []float32
			switch {
			case f < s.same:
				v = same
			case row == 0 && s.template(f):
				v = template
			case row == 2 && s.dup(f):
				v = prev
			default:
				v = near(t)
			}
			in.rows = append(in.rows, v...)
			prev = v
		}
		in.offs = append(in.offs, in.offs[f]+size)
	}
	for range in.offs[len(in.offs)-1] {
		in.tokens = append(in.tokens, int32(r.next()%50000))
	}
	for range s.bg {
		in.bg = append(in.bg, vec()...)
	}
	for _, q := range s.questions {
		var rows []float32
		for row := 0; row < q.rows; row++ {
			switch {
			case q.topic == -2:
				rows = append(rows, same...)
			case q.topic == -1:
				rows = append(rows, near(topics[row%s.topics])...)
			default:
				rows = append(rows, near(topics[q.topic])...)
			}
		}
		in.questions = append(in.questions, rows)
		in.ks = append(in.ks, q.k)
	}
	return in
}

// f32Bytes is the little endian bytes of floats.
func f32Bytes(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// i32Bytes is the little endian bytes of int32 values.
func i32Bytes(v []int32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], uint32(x))
	}
	return b
}

// u16Bytes is the little endian bytes of halves.
func u16Bytes(v []uint16) []byte {
	b := make([]byte, 2*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint16(b[2*i:], x)
	}
	return b
}

// boolBytes is the bytes of the device's int32 flags (1 = true).
func boolBytes(v []bool) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		if x {
			b[4*i] = 1
		}
	}
	return b
}

func inputsDigest(in genInputs) [32]byte {
	h := sha256.New()
	h.Write(f32Bytes(in.rows))
	for _, t := range in.tokens {
		_ = binary.Write(h, binary.LittleEndian, t)
	}
	for _, o := range in.offs {
		_ = binary.Write(h, binary.LittleEndian, int64(o))
	}
	h.Write(f32Bytes(in.bg))
	for i, q := range in.questions {
		h.Write(f32Bytes(q))
		_ = binary.Write(h, binary.LittleEndian, int64(in.ks[i]))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Fixture is what the reference computed for one input (the type the reference program wrote).
type Fixture struct {
	Arch    string
	Inputs  [32]byte
	K       int
	Arrays  map[string][]byte   // little endian, the device bytes
	Digests map[string][32]byte // sha256 of the device bytes of the larger arrays
	M       []int               // rows scored per question
}

// reference is one fixture case: its inputs and the reference's results, and the port's cloud of them when it is built.
type reference struct {
	spec  genSpec
	in    genInputs
	fx    Fixture
	cloud *cloud
	steps steps
}

// uAt creates the file of U at p, the way the cache's Create does in a build.
func uAt(p string) func() (*os.File, error) {
	return func() (*os.File, error) { return os.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600) }
}

// loadFixture reads the fixture of the case name for this architecture and checks that the generator still makes its inputs.
func loadFixture(t testing.TB, name string) *reference {
	t.Helper()
	var spec genSpec
	for _, s := range genSpecs() {
		if s.name == name {
			spec = s
		}
	}
	raw, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("curves_%s_%s.gob.gz", name, runtime.GOARCH)))
	require.NoError(t, err, "the reference ran on arm64 and amd64 only")
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	ref := &reference{spec: spec, in: generate(spec)}
	require.NoError(t, gob.NewDecoder(zr).Decode(&ref.fx))
	require.Equal(t, ref.fx.Inputs, inputsDigest(ref.in), "the generator no longer makes the fixture's inputs")
	return ref
}

// loadReference is loadFixture with the port's cloud of the inputs built.
func loadReference(t testing.TB, name string) *reference {
	t.Helper()
	ref := loadFixture(t, name)
	var err error
	ref.cloud, ref.steps, err = buildCloud(context.Background(), ref.in.d, offsOf(ref.in.offs), rowsSource(ref.in.rows), ref.in.bg, uAt(filepath.Join(t.TempDir(), "u")))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ref.cloud.close()) })
	return ref
}

// newCloudOf is the cloud of the fixture's units before any step ran.
func (r *reference) newCloudOf() *cloud {
	return &cloud{n: r.in.offs[len(r.in.offs)-1], d: r.in.d, offs: offsOf(r.in.offs)}
}

// centered runs center on the fixture's rows into a file of the test.
func (r *reference) centered(t testing.TB) (*cloud, []uint64) {
	t.Helper()
	c := r.newCloudOf()
	keys, err := c.center(context.Background(), rowsSource(r.in.rows), uAt(filepath.Join(t.TempDir(), "u")))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, c.close()) })
	return c, keys
}

// offsOf converts unit offsets to int32.
func offsOf(offs []int) []int32 {
	out := make([]int32, len(offs))
	for i, o := range offs {
		out[i] = int32(o)
	}
	return out
}

// rowsSource hands rows out as a rowSource.
func rowsSource(rows []float32) rowSource {
	b := f32Bytes(rows)
	return func(lo, hi int, dst []byte) int {
		d := len(dst) / max(hi-lo, 1)
		return copy(dst, b[lo*d:hi*d])
	}
}

// same checks the bytes got against the reference's array name, whole or by its digest.
func (r *reference) same(t *testing.T, name string, got []byte) {
	t.Helper()
	if want, ok := r.fx.Arrays[name]; ok {
		require.Equal(t, len(want), len(got), name)
		for i := range want {
			if want[i] != got[i] {
				assert.Failf(t, "differs from the reference", "%s: first difference at byte %d", name, i)
				return
			}
		}
		return
	}
	want, ok := r.fx.Digests[name]
	require.True(t, ok, "the reference has no %s", name)
	assert.Equal(t, want, sha256.Sum256(got), name)
}

func TestBuildCloud(t *testing.T) {
	for _, name := range []string{"small", "large"} {
		ref := loadReference(t, name)
		c := ref.cloud
		t.Run(name+" is the reference bit for bit", func(t *testing.T) {
			assert.Equal(t, ref.fx.K, c.k)
			ref.same(t, "mu", f32Bytes(c.mu))
			ref.same(t, "u", c.u)
			ref.same(t, "mult", f32Bytes(c.mult))
			ref.same(t, "shared", boolBytes(c.shared))
			ref.same(t, "hub", f32Bytes(c.hub))
			ref.same(t, "bg", f32Bytes(c.bg))
			ref.same(t, "cenh", u16Bytes(c.cenH))
			ref.same(t, "listoff", i32Bytes(c.listOff))
			ref.same(t, "listrows", i32Bytes(c.listRow))
		})
	}

	in := loadFixture(t, "small").in
	build := func(offs []int32, src rowSource, bg []float32) error {
		c, _, err := buildCloud(context.Background(), in.d, offs, src, bg, uAt(filepath.Join(t.TempDir(), "u")))
		if err == nil {
			require.NoError(t, c.close())
		}
		return err
	}
	src := rowsSource(in.rows)

	t.Run("writes U to its file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "u")
		c, _, err := buildCloud(context.Background(), in.d, offsOf(in.offs), src, in.bg, uAt(p))
		require.NoError(t, err)
		defer c.close()
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, c.u, b)
	})

	t.Run("refuses a unit without rows", func(t *testing.T) {
		assert.ErrorIs(t, build([]int32{0, 5, 5, 10}, src, in.bg), errInvalid)
	})

	t.Run("refuses offsets that do not start at 0", func(t *testing.T) {
		assert.ErrorIs(t, build([]int32{1, 5}, src, in.bg), errInvalid)
	})

	t.Run("refuses background rows of another width", func(t *testing.T) {
		assert.ErrorIs(t, build(offsOf(in.offs), src, in.bg[:in.d+1]), errInvalid)
		assert.ErrorIs(t, build(offsOf(in.offs), src, nil), errInvalid)
	})

	t.Run("refuses a source that hands out fewer rows", func(t *testing.T) {
		short := func(lo, hi int, dst []byte) int { return src(lo, hi, dst) - 4 }
		assert.ErrorIs(t, build(offsOf(in.offs), short, in.bg), errInvalid)
	})

	t.Run("stops when the context ends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err := buildCloud(ctx, in.d, offsOf(in.offs), src, in.bg, uAt(filepath.Join(t.TempDir(), "u")))
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestCloud_close(t *testing.T) {
	t.Run("releases the mapping and the file once", func(t *testing.T) {
		c, _ := loadFixture(t, "small").centered(t)
		require.NoError(t, c.close())
		assert.Nil(t, c.u)
		assert.Nil(t, c.file)
		assert.NoError(t, c.close())
	})
}

func TestCloud_row(t *testing.T) {
	t.Run("is the halves of one row", func(t *testing.T) {
		c := &cloud{n: 3, d: 2, u: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
		assert.Equal(t, []byte{5, 6, 7, 8}, c.row(1))
	})
}

func TestCloud_floats(t *testing.T) {
	t.Run("reads the rows asked for in their order", func(t *testing.T) {
		c := &cloud{n: 3, d: 2, u: u16Bytes([]uint16{0x3c00, 0x4000, 0x4200, 0x4400, 0xbc00, 0})}
		assert.Equal(t, [][]float32{{-1, 0}, {1, 2}, {-1, 0}}, c.floats([]int32{2, 0, 2}))
	})
}

func TestRowFloats(t *testing.T) {
	t.Run("reads little endian floats", func(t *testing.T) {
		dst := make([]float32, 2)
		rowFloats(f32Bytes([]float32{1.5, -3}), dst)
		assert.Equal(t, []float32{1.5, -3}, dst)
	})
}

func TestNorm(t *testing.T) {
	t.Run("makes the centred row unit length", func(t *testing.T) {
		assert.InDelta(t, 0.2, norm([]float32{4, 5}, []float32{1, 1}), 1e-7)
	})

	t.Run("is finite for a zero row, which stays zero", func(t *testing.T) {
		assert.InEpsilon(t, 1e12, norm([]float32{1, 1}, []float32{1, 1}), 1e-6)
	})
}

func TestCloud_center(t *testing.T) {
	ref := loadFixture(t, "large")
	c, keys := ref.centered(t)

	t.Run("means and halves are the reference bit for bit", func(t *testing.T) {
		ref.same(t, "mu", f32Bytes(c.mu))
		ref.same(t, "u", c.u)
	})

	t.Run("keys are the FNV-1a hashes of the raw rows' bits", func(t *testing.T) {
		require.Len(t, keys, c.n)
		h := uint64(14695981039346656037)
		for _, v := range ref.in.rows[5*c.d : 6*c.d] {
			h ^= uint64(math.Float32bits(v))
			h *= 1099511628211
		}
		assert.Equal(t, h, keys[5])
		assert.Equal(t, keys[0], keys[1], "the identical rows of the same units")
	})
}

func TestCloud_multiplicity(t *testing.T) {
	ref := loadFixture(t, "large")
	c, keys := ref.centered(t)
	c.multiplicity(keys)

	t.Run("is the reference bit for bit", func(t *testing.T) {
		ref.same(t, "mult", f32Bytes(c.mult))
		ref.same(t, "shared", boolBytes(c.shared))
	})

	t.Run("counts copies inside one unit without sharing them", func(t *testing.T) {
		c := &cloud{n: 5, offs: []int32{0, 3, 5}}
		c.multiplicity([]uint64{7, 7, 1, 2, 3})
		assert.Equal(t, []float32{2, 2, 1, 1, 1}, c.mult)
		assert.Equal(t, []bool{false, false, false, false, false}, c.shared)
	})

	t.Run("shares copies in other units", func(t *testing.T) {
		c := &cloud{n: 4, offs: []int32{0, 2, 4}}
		c.multiplicity([]uint64{9, 1, 9, 9})
		assert.Equal(t, []float32{3, 1, 3, 3}, c.mult)
		assert.Equal(t, []bool{true, false, true, true}, c.shared)
	})
}

func TestTopInsert(t *testing.T) {
	t.Run("keeps the largest values descending", func(t *testing.T) {
		top := []float32{5, 3, 1}
		topInsert(top, 4)
		assert.Equal(t, []float32{5, 4, 3}, top)
		topInsert(top, 9)
		assert.Equal(t, []float32{9, 5, 4}, top)
	})

	t.Run("leaves out a value not above the smallest", func(t *testing.T) {
		top := []float32{5, 3, 1}
		topInsert(top, 1)
		topInsert(top, float32(math.NaN()))
		assert.Equal(t, []float32{5, 3, 1}, top)
	})
}

func TestTopMean(t *testing.T) {
	t.Run("averages the finite values", func(t *testing.T) {
		assert.Equal(t, float32(2), topMean([]float32{3, 1, float32(math.Inf(-1))}))
	})

	t.Run("is zero for an empty list", func(t *testing.T) {
		assert.Zero(t, topMean(emptyTop()))
	})
}

func TestEmptyTop(t *testing.T) {
	t.Run("is hubK times -inf", func(t *testing.T) {
		top := emptyTop()
		require.Len(t, top, hubK)
		for _, v := range top {
			assert.True(t, math.IsInf(float64(v), -1))
		}
	})
}

func TestCloud_hubness(t *testing.T) {
	for _, name := range []string{"small", "large"} {
		ref := loadFixture(t, name)
		c, _ := ref.centered(t)
		c.hubness()
		t.Run(name+" is the reference bit for bit", func(t *testing.T) {
			ref.same(t, "hub", f32Bytes(c.hub))
		})
	}

	t.Run("does not count a reference row for itself", func(t *testing.T) {
		c := &cloud{n: 2, d: 2, u: u16Bytes([]uint16{0x3c00, 0, 0, 0x3c00})}
		c.hubness()
		assert.Equal(t, []float32{0, 0}, c.hub, "each row sees only the other, orthogonal one")
	})
}

// BenchmarkBuildCloud measures the steps of a build (centring to e-means) of 20000 rows of width 256 in units of 125 rows.
func BenchmarkBuildCloud(b *testing.B) {
	const n, d = 20000, 256
	rows := make([]float32, 0, n*d)
	for _, r := range testRows(7, n, d) {
		rows = append(rows, r...)
	}
	var offs []int32
	for o := 0; o <= n; o += 125 {
		offs = append(offs, int32(o))
	}
	p := filepath.Join(b.TempDir(), "u")
	b.ReportAllocs()
	for b.Loop() {
		c, _, err := buildCloud(context.Background(), d, offs, rowsSource(rows), rows[:3*d], uAt(p))
		require.NoError(b, err)
		require.NoError(b, c.close())
	}
}
