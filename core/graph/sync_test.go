package graph

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadState(t *testing.T) {
	t.Run("a workspace without a graph has the zero state", func(t *testing.T) {
		ws, _ := newWS(t)
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, State{}, st)
	})
	t.Run("a corrupt facet is an error", func(t *testing.T) {
		ws, _ := newWS(t)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, metaState, "{") }))
		_, err := loadState(ctx, ws)
		assert.Error(t, err)
	})
}

func TestPutState(t *testing.T) {
	t.Run("a stored state is loaded back", func(t *testing.T) {
		ws, _ := newWS(t)
		st := State{AliasSig: "a", Algo: "graph-v148", Windows: 9, Blobs: 2, SegSeq: 3, Seg: "s", Part: "p", PartSeg: 3, Fine: 4}
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return putState(tx, ws.RootID, st) }))
		got, err := loadState(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, st, got)
	})
}

func TestAliasSig(t *testing.T) {
	t.Run("does not depend on the order of the map", func(t *testing.T) {
		assert.Equal(t, aliasSig(map[string]string{"a": "b", "c": "d"}), aliasSig(map[string]string{"c": "d", "a": "b"}))
	})
	t.Run("a changed alias changes it", func(t *testing.T) {
		assert.NotEqual(t, aliasSig(map[string]string{"a": "b"}), aliasSig(map[string]string{"a": "c"}))
	})
	t.Run("keys and values cannot be shifted into each other", func(t *testing.T) {
		assert.NotEqual(t, aliasSig(map[string]string{"ab": "c"}), aliasSig(map[string]string{"a": "bc"}))
	})
	t.Run("an empty table has a signature too", func(t *testing.T) {
		assert.Len(t, aliasSig(nil), 16)
	})
}

func TestApplyEnt(t *testing.T) {
	t.Run("a new row takes the key and the name", func(t *testing.T) {
		var row catalog.Entity
		applyEnt(&row, "c:x", &entAcc{Name: "X", Atoms: 2, Blobs: 1, Score: 1.5, Types: map[string]int{"person": 2}})
		assert.Equal(t, catalog.Entity{Key: "c:x", Name: "X", Atoms: 2, Blobs: 1, Score: 1.5, Types: map[string]int{"person": 2}, Typ: "person", Origin: catalog.OriginModel}, row)
	})
	t.Run("the most frequent type wins, a tie the smaller name", func(t *testing.T) {
		row := catalog.Entity{Key: "c:x", Types: map[string]int{"b": 1}}
		applyEnt(&row, "c:x", &entAcc{Types: map[string]int{"a": 1}})
		assert.Equal(t, "a", row.Typ)
	})
	t.Run("a grammar mention makes it a grammar entity", func(t *testing.T) {
		var row catalog.Entity
		applyEnt(&row, "sec:x", &entAcc{Atoms: 1, Grammar: 1})
		assert.Equal(t, catalog.OriginGrammar, row.Origin)
	})
	t.Run("a retracted type goes and no types is nil", func(t *testing.T) {
		row := catalog.Entity{Key: "c:x", Atoms: 2, Types: map[string]int{"person": 2}}
		applyEnt(&row, "c:x", &entAcc{Atoms: -2, Types: map[string]int{"person": -2}})
		assert.Nil(t, row.Types)
		assert.Empty(t, row.Typ)
		assert.Zero(t, row.Atoms)
	})
}

func TestIntern_of(t *testing.T) {
	t.Run("numbers keys in order of first sight and keeps them", func(t *testing.T) {
		in := &intern{id: map[string]uint32{}}
		for _, c := range []struct {
			key  string
			want uint32
		}{{"b", 0}, {"a", 1}, {"b", 0}} {
			i, err := in.of(c.key)
			require.NoError(t, err)
			assert.Equal(t, c.want, i)
		}
		assert.Equal(t, []string{"b", "a"}, in.names)
	})
}

func TestToU32(t *testing.T) {
	for _, v := range []int64{0, 7, math.MaxUint32} {
		t.Run("converts "+strconv.FormatInt(v, 10), func(t *testing.T) {
			got, err := toU32(v, "count")
			require.NoError(t, err)
			assert.Equal(t, uint64(v), uint64(got))
		})
	}
	for _, v := range []int64{-1, math.MaxUint32 + 1, math.MaxInt64} {
		t.Run("refuses "+strconv.FormatInt(v, 10)+" instead of wrapping", func(t *testing.T) {
			_, err := toU32(v, "count")
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
}

func TestUnpair(t *testing.T) {
	t.Run("returns the ends pairKey packed, the smaller first", func(t *testing.T) {
		a, b := unpair(pairKey(math.MaxUint32, 3))
		assert.Equal(t, uint32(3), a)
		assert.Equal(t, uint32(math.MaxUint32), b)
	})
}

func TestPairKey(t *testing.T) {
	t.Run("is the same in both directions", func(t *testing.T) {
		assert.Equal(t, pairKey(3, 7), pairKey(7, 3))
	})
	t.Run("holds the smaller end high", func(t *testing.T) {
		assert.Equal(t, uint64(3)<<32|7, pairKey(7, 3))
	})
}

func TestSyncCounts(t *testing.T) {
	t.Run("the first sync is a full count", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(1, 2, 4))
		rep := build(t, ws, eng, nil)
		assert.True(t, rep.Sync.Full)
		assert.Equal(t, "no graph yet", rep.Sync.Reason)
		assert.Equal(t, 2, rep.Sync.Live)
	})
	t.Run("nothing changed: the state is reported as it is", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(1, 2, 4))
		build(t, ws, eng, nil)
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		rep, err := syncCounts(ctx, ws, defaultParams())
		require.NoError(t, err)
		assert.False(t, rep.Full)
		assert.Equal(t, st.SegSeq, rep.SegSeq, "no new segment")
		assert.Equal(t, st.Entities, rep.Entities)
	})
	t.Run("other parameters recount", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(1, 2, 4))
		build(t, ws, eng, nil)
		p := defaultParams()
		p.MaxWindowKeys = 3
		rep, err := syncCounts(ctx, ws, p)
		require.NoError(t, err)
		assert.True(t, rep.Full)
		assert.Equal(t, "algorithm or parameters changed", rep.Reason)
	})
	t.Run("a manual alias recounts the stored sets and merges the entities", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 4, 8))
		m := &fakeModel{}
		build(t, ws, eng, m)
		before := snapshot(t, ws)
		var a, b string
		for _, k := range sortedKeys(before.Ents) {
			if strings.HasPrefix(k, "c:terma") {
				if a == "" {
					a = k
				} else if b == "" {
					b = k
				}
			}
		}
		require.NotEmpty(t, b)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return tx.PutRow(ws.RootID, catalog.TableAlias, a, []byte(b)) }))
		texts := m.texts
		rep := build(t, ws, eng, m)
		assert.True(t, rep.Sync.Full)
		assert.Equal(t, "alias table changed", rep.Sync.Reason)
		assert.Equal(t, texts, m.texts, "an alias recounts the stored mention sets; no model call, no reparse")
		after := snapshot(t, ws)
		assert.NotContains(t, after.Ents, a)
		assert.Contains(t, after.Ents, b)
	})
	t.Run("a segment object the catalog points at that is gone is an error", func(t *testing.T) {
		ws, eng := newWS(t)
		files := corpus(1, 2, 4)
		putAll(t, ws, files)
		build(t, ws, eng, nil)
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		require.NoError(t, ws.Blobs.Delete(ctx, st.Seg))
		put(t, ws, "t0/d00.md", files["t0/d00.md"]+"\nein neuer Absatz mit TermQneu und TermQalt darin.\n")
		_, err = Build(ctx, ws, Options{Engine: eng, Level: func(string) string { return catalog.LevelStruct }})
		assert.ErrorIs(t, err, blob.ErrNotFound)
	})
}

func TestSetVersions(t *testing.T) {
	t.Run("the version of every set", func(t *testing.T) {
		ws, eng := newWS(t)
		files := corpus(1, 2, 4)
		putAll(t, ws, files)
		build(t, ws, eng, nil)
		vs, err := SetVersions(ctx, ws)
		require.NoError(t, err)
		want := map[string]string{}
		for _, text := range files {
			want[blob.Sum([]byte(text))] = (&Publisher{}).version()
		}
		assert.Equal(t, want, vs)
	})
	t.Run("none without a build", func(t *testing.T) {
		ws, _ := newWS(t)
		vs, err := SetVersions(ctx, ws)
		require.NoError(t, err)
		assert.Empty(t, vs)
	})
}
