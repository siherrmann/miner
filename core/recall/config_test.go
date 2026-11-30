package recall

import (
	"bytes"
	"encoding/gob"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/model"
)

// recallEvents are the journal events of Configure.
func recallEvents(t testing.TB, ws *knowledge.Workspace) []catalog.Event {
	t.Helper()
	evs, err := ws.Events(ctx, catalog.EventFilter{Op: "recall"})
	require.NoError(t, err)
	return evs
}

// encodeBackground is the blob CreateBackground stores.
func encodeBackground(t testing.TB, bg backgroundRows) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, gob.NewEncoder(&b).Encode(bg))
	return b.Bytes()
}

func TestScopeKey(t *testing.T) {
	t.Run("an empty list is no list", func(t *testing.T) {
		assert.Equal(t, scopeKey(model.RowFilter{NoTests: true}), scopeKey(model.RowFilter{NoTests: true, SkipExt: []string{}, SkipPrefix: []string{}}))
	})

	t.Run("differs for another scope", func(t *testing.T) {
		assert.NotEqual(t, scopeKey(model.RowFilter{}), scopeKey(model.RowFilter{SkipExt: []string{".css"}}))
		assert.NotEqual(t, scopeKey(model.RowFilter{}), scopeKey(model.RowFilter{Dir: "proj"}))
	})
}

func TestUpdateRecall(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())
	scope := model.RowFilter{Dir: "proj", NoTests: true, SkipExt: []string{".css"}, SkipPrefix: []string{"vendor"}}

	t.Run("stores the signature and the scope and journals it", func(t *testing.T) {
		require.NoError(t, UpdateRecall(ctx, ws, "sig-a", scope))
		cfg, ok, err := configured(ctx, ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, Config{Sig: "sig-a", Scope: scope}, cfg)
		assert.Len(t, recallEvents(t, ws), 1)
	})

	t.Run("the same configuration again changes nothing", func(t *testing.T) {
		require.NoError(t, UpdateRecall(ctx, ws, "sig-a", scope))
		assert.Len(t, recallEvents(t, ws), 1)
	})

	t.Run("a new signature replaces the old", func(t *testing.T) {
		require.NoError(t, UpdateRecall(ctx, ws, "sig-b", scope))
		cfg, _, err := configured(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, "sig-b", cfg.Sig)
		assert.Len(t, recallEvents(t, ws), 2)
	})

	t.Run("refuses an empty signature", func(t *testing.T) {
		assert.ErrorIs(t, UpdateRecall(ctx, ws, "", scope), errInvalid)
	})
}

func TestGetRecall(t *testing.T) {
	t.Run("nothing configured is not ok", func(t *testing.T) {
		_, _, ok, err := GetRecall(ctx, openOn(t, newStore(t), t.TempDir()))
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("the configuration and the state of its cloud", func(t *testing.T) {
		c := newCorpus(t, newStore(t))
		require.NoError(t, UpdateRecall(ctx, c.ws, testSig, testScope))
		cfg, st, ok, err := GetRecall(ctx, c.ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, testSig, cfg.Sig)
		assert.Equal(t, State{Atoms: len(c.atoms)}, st)
	})
}

func TestConfigured(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())

	t.Run("is nothing before UpdateRecall", func(t *testing.T) {
		_, ok, err := configured(ctx, ws)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("refuses a configuration that does not parse", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, metaConfig, "[") }))
		_, _, err := configured(ctx, ws)
		assert.Error(t, err)
	})
}

func TestDecodeBackground(t *testing.T) {
	t.Run("reads the rows and their width", func(t *testing.T) {
		bg, d, err := decodeBackground(encodeBackground(t, backgroundRows{Version: version, Tokens: []int32{1, 2}, Rows: []float32{1, 2, 3, 4, 5, 6}}))
		require.NoError(t, err)
		assert.Equal(t, 3, d)
		assert.Equal(t, []int32{1, 2}, bg.Tokens)
	})

	t.Run("refuses another version", func(t *testing.T) {
		_, _, err := decodeBackground(encodeBackground(t, backgroundRows{Version: "recall-v0", Tokens: []int32{1}, Rows: []float32{1}}))
		assert.ErrorIs(t, err, errInvalid)
	})

	t.Run("refuses rows that are not whole", func(t *testing.T) {
		_, _, err := decodeBackground(encodeBackground(t, backgroundRows{Version: version, Tokens: []int32{1, 2}, Rows: []float32{1, 2, 3}}))
		assert.ErrorIs(t, err, errInvalid)
	})

	t.Run("refuses bytes that are no rows", func(t *testing.T) {
		_, _, err := decodeBackground([]byte{1, 2, 3})
		assert.Error(t, err)
	})
}

func TestWidth(t *testing.T) {
	for name, c := range map[string]struct {
		tokens int
		floats int
		want   int
	}{
		"whole rows":       {2, 6, 3},
		"no tokens":        {0, 6, 0},
		"no rows":          {2, 0, 0},
		"not whole":        {2, 5, 0},
		"wider than maxD":  {1, maxD + 1, 0},
		"one row of maxD":  {1, maxD, maxD},
		"rows of width 1s": {4, 4, 1},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := width(make([]int32, c.tokens), make([]float32, c.floats))
			if c.want == 0 {
				assert.ErrorIs(t, err, errInvalid)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, d)
		})
	}
}

func TestBackgroundHash(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())

	t.Run("is empty before PutBackground", func(t *testing.T) {
		h, err := backgroundHash(ctx, ws, "sig")
		require.NoError(t, err)
		assert.Empty(t, h)
	})

	t.Run("is the blob of the rows of the signature", func(t *testing.T) {
		require.NoError(t, CreateBackground(ctx, ws, "sig", []int32{1}, []float32{1, 2}))
		h, err := backgroundHash(ctx, ws, "sig")
		require.NoError(t, err)
		ok, err := ws.Blobs.Has(ctx, h)
		require.NoError(t, err)
		assert.True(t, ok)
	})
}

func TestGetBackground(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())

	t.Run("is pending until the rows are handed in", func(t *testing.T) {
		p, err := GetBackground(ctx, ws, "sig")
		require.NoError(t, err)
		assert.True(t, p)
		require.NoError(t, CreateBackground(ctx, ws, "sig", []int32{1}, []float32{1, 2}))
		p, err = GetBackground(ctx, ws, "sig")
		require.NoError(t, err)
		assert.False(t, p)
	})

	t.Run("is per signature", func(t *testing.T) {
		p, err := GetBackground(ctx, ws, "other")
		require.NoError(t, err)
		assert.True(t, p)
	})
}

func TestCreateBackground(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())

	t.Run("replaces the rows stored before and drops their blob", func(t *testing.T) {
		require.NoError(t, CreateBackground(ctx, ws, "sig", []int32{1}, []float32{1, 2}))
		old, err := backgroundHash(ctx, ws, "sig")
		require.NoError(t, err)
		require.NoError(t, CreateBackground(ctx, ws, "sig", []int32{1, 2}, []float32{3, 4, 5, 6}))
		rows, d, h, err := background(ctx, ws, "sig")
		require.NoError(t, err)
		assert.Equal(t, []float32{3, 4, 5, 6}, rows)
		assert.Equal(t, 2, d)
		assert.NotEqual(t, old, h)
		ok, err := ws.Blobs.Has(ctx, old)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("refuses rows that are not whole", func(t *testing.T) {
		assert.ErrorIs(t, CreateBackground(ctx, ws, "sig", []int32{1, 2}, []float32{1, 2, 3}), errInvalid)
	})

	t.Run("refuses an empty signature", func(t *testing.T) {
		assert.ErrorIs(t, CreateBackground(ctx, ws, "", []int32{1}, []float32{1}), errInvalid)
	})
}

func TestBackground(t *testing.T) {
	ws := openOn(t, newStore(t), t.TempDir())

	t.Run("is ErrNoBackground before PutBackground", func(t *testing.T) {
		_, _, _, err := background(ctx, ws, "sig")
		assert.ErrorIs(t, err, ErrNoBackground)
	})

	t.Run("refuses a blob that is no rows", func(t *testing.T) {
		h, err := ws.Blobs.Put(ctx, []byte("not rows"))
		require.NoError(t, err)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, metaBg+rowstore.Name("sig"), h) }))
		_, _, _, err = background(ctx, ws, "sig")
		assert.Error(t, err)
	})
}

// FuzzDecodeBackground checks that background rows from the store either fail to decode or are whole rows of a bounded width.
func FuzzDecodeBackground(f *testing.F) {
	f.Add(encodeBackground(f, backgroundRows{Version: version, Tokens: []int32{1, 2}, Rows: []float32{1, 2, 3, 4}}))
	f.Add(encodeBackground(f, backgroundRows{Version: version, Tokens: []int32{1, 2}, Rows: []float32{1, 2, 3}}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		bg, d, err := decodeBackground(b)
		if err != nil {
			return
		}
		assert.Positive(t, d)
		assert.LessOrEqual(t, d, maxD)
		assert.Equal(t, len(bg.Tokens)*d, len(bg.Rows))
	})
}
