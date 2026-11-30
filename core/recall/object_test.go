package recall

import (
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// smallObject is a valid object of 4 rows of width 2 in 2 units and 2 clusters.
func smallObject() *object {
	return &object{Version: version, N: 4, D: 2, K: 2,
		Mu: []float32{0.5, -0.5}, Mult: []float32{1, 1, 2, 2}, Hub: []float32{0.1, 0.2, 0.3, 0.4}, Bg: []float32{0, 0.1, 0.2, 0.3},
		Shared: []bool{false, false, true, true}, Offs: []int32{0, 2, 4}, ListOff: []int32{0, 3, 4}, ListRow: []int32{0, 2, 3, 1},
		CenH:  []uint16{0x3c00, 0, 0, 0x3c00},
		Atoms: []model.RowAtom{{Atom: model.Atom{Hash: "a", Text: "first", Path: "a.md", Line: 1}}, {Atom: model.Atom{Hash: "b", Text: "second", Path: "b.md"}, Head: "// b.md"}}}
}

func TestObjectOf(t *testing.T) {
	t.Run("holds the tables of the cloud and its atoms", func(t *testing.T) {
		ref := loadReference(t, "small")
		atoms := make([]model.RowAtom, len(ref.in.offs)-1)
		o := objectOf(ref.cloud, atoms)
		require.NoError(t, o.check())
		assert.Equal(t, version, o.Version)
		assert.Equal(t, ref.cloud.hub, o.Hub)
		assert.Equal(t, ref.cloud.cenH, o.CenH)
		assert.Len(t, o.Atoms, len(atoms))
	})
}

func TestObject_encode(t *testing.T) {
	t.Run("decodes to the same object", func(t *testing.T) {
		raw, err := smallObject().encode()
		require.NoError(t, err)
		got, err := decodeObject(raw)
		require.NoError(t, err)
		assert.Equal(t, smallObject(), got)
	})
}

func TestDecodeObject(t *testing.T) {
	t.Run("refuses bytes that are no object", func(t *testing.T) {
		_, err := decodeObject([]byte("no gob"))
		assert.Error(t, err)
	})

	t.Run("refuses another version", func(t *testing.T) {
		o := smallObject()
		o.Version = "recall-v0"
		raw, err := o.encode()
		require.NoError(t, err)
		_, err = decodeObject(raw)
		assert.ErrorIs(t, err, errInvalid)
	})

	t.Run("refuses an object whose tables do not fit", func(t *testing.T) {
		o := smallObject()
		o.ListRow[0] = 9
		raw, err := o.encode()
		require.NoError(t, err)
		_, err = decodeObject(raw)
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestObject_check(t *testing.T) {
	t.Run("accepts a valid object", func(t *testing.T) {
		assert.NoError(t, smallObject().check())
	})

	for name, spoil := range map[string]func(o *object){
		"no rows":                      func(o *object) { o.N = 0 },
		"too wide":                     func(o *object) { o.D = maxD + 1 },
		"more clusters than rows":      func(o *object) { o.K = 5 },
		"no clusters":                  func(o *object) { o.K = 0 },
		"means of another width":       func(o *object) { o.Mu = o.Mu[:1] },
		"centroids of another size":    func(o *object) { o.CenH = o.CenH[:3] },
		"a short table":                func(o *object) { o.Bg = o.Bg[:3] },
		"no units":                     func(o *object) { o.Atoms, o.Offs = nil, []int32{0} },
		"units that end early":         func(o *object) { o.Offs[2] = 3 },
		"units that go back":           func(o *object) { o.Offs[1] = 5 },
		"more offsets than units":      func(o *object) { o.Offs = []int32{0, 1, 2, 4} },
		"clusters that go back":        func(o *object) { o.ListOff = []int32{0, 4, 4}; o.ListOff[1] = 5 },
		"a cluster row outside":        func(o *object) { o.ListRow[2] = 4 },
		"a negative cluster row":       func(o *object) { o.ListRow[2] = -1 },
		"cluster offsets of another k": func(o *object) { o.ListOff = []int32{0, 4} },
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			o := smallObject()
			spoil(o)
			assert.ErrorIs(t, o.check(), errInvalid)
		})
	}
}

func TestObject_cloud(t *testing.T) {
	t.Run("is the cloud of the object over its rows", func(t *testing.T) {
		u := make([]byte, 4*2*2)
		c, err := smallObject().cloud(u)
		require.NoError(t, err)
		assert.Equal(t, 4, c.n)
		assert.Equal(t, 2, c.k)
		assert.Equal(t, smallObject().ListRow, c.listRow)
	})

	t.Run("refuses rows of another size", func(t *testing.T) {
		_, err := smallObject().cloud(make([]byte, 15))
		assert.ErrorIs(t, err, errInvalid)
	})
}

// FuzzDecodeObject checks that any cloud object either fails to decode or can be searched without a panic or a read outside its tables.
func FuzzDecodeObject(f *testing.F) {
	raw, err := smallObject().encode()
	require.NoError(f, err)
	f.Add(raw)
	f.Add(raw[:len(raw)/2])
	bad := smallObject()
	bad.Offs[1] = 7
	raw, err = bad.encode()
	require.NoError(f, err)
	f.Add(raw)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		o, err := decodeObject(b)
		if err != nil {
			return
		}
		if int64(o.N)*int64(o.D) > 1<<16 {
			return // a valid object too large to search here: what bounds it is checked above
		}
		c, err := o.cloud(make([]byte, o.N*o.D*2))
		require.NoError(t, err)
		q := c.newQuery([][]float32{make([]float32, o.D)})
		q.preselect()
		q.similarity()
		q.questionHubness()
		us := c.unitScores(q.scores(scoreContrast | scoreCSLS))
		for _, u := range selectUnits(us, 3) {
			if u >= 0 {
				_ = o.Atoms[u]
			}
		}
	})
}
