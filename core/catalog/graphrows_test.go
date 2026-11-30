package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// graphCat returns a catalog after fn ran in a transaction.
func graphCat(t *testing.T, fn func(tx *Tx) error) *Catalog {
	t.Helper()
	c := newCatalog(t)
	write(t, c, fn)
	return c
}

// sampleMentions is a mention set with one atom and one model mention.
var sampleMentions = MentionSet{Blob: "h1", Version: "v1", Atoms: []AtomRef{{Start: 0, End: 10, Hash: "abc"}},
	Mentions: []Mention{{Atom: 0, Window: 0, Start: 1, End: 4, Key: "c:miete", Raw: "Miete", Typ: "legal concept", Score: 0.9, Origin: OriginModel}}}

func TestGetEntity(t *testing.T) {
	c := graphCat(t, func(tx *Tx) error {
		require.NoError(t, PutEntity(tx, testRoot, Entity{Key: "c:miete", Name: "Miete", Typ: "legal concept", Origin: OriginModel, Atoms: 5, Score: 3.5}))
		return tx.PutRow(testRoot, TableEntity, "broken", []byte("{"))
	})
	t.Run("reads the row", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			e, err := GetEntity(tx, testRoot, "c:miete")
			require.NoError(t, err)
			assert.Equal(t, "Miete", e.Name)
			assert.InDelta(t, 3.5, e.Score, 1e-9)
			return nil
		})
	})
	t.Run("a missing entity is not found", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			_, err := GetEntity(tx, testRoot, "none")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("a broken row is an error", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			_, err := GetEntity(tx, testRoot, "broken")
			assert.Error(t, err)
			return nil
		})
	})
}

func TestPutEntity(t *testing.T) {
	t.Run("stores the entity under its key", func(t *testing.T) {
		want := Entity{Key: "norm:bgb/§ 1", Name: "§ 1", Origin: OriginGrammar, Atoms: 2, Blobs: 1, Types: map[string]int{"norm": 2}, Aliases: []string{"x"}}
		c := graphCat(t, func(tx *Tx) error { return PutEntity(tx, testRoot, want) })
		read(t, c, func(tx *Tx) error {
			got, err := GetEntity(tx, testRoot, want.Key)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			return nil
		})
	})
}

func TestGetMentions(t *testing.T) {
	c := graphCat(t, func(tx *Tx) error { return PutMentions(tx, testRoot, sampleMentions) })
	t.Run("reads the set with its root and blob", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			m, err := GetMentions(tx, testRoot, "h1")
			require.NoError(t, err)
			assert.Equal(t, "v1", m.Version)
			assert.Equal(t, testRoot, m.Root)
			assert.Equal(t, "h1", m.Blob)
			require.Len(t, m.Mentions, 1)
			assert.Equal(t, "Miete", m.Mentions[0].Raw)
			assert.InDelta(t, 0.9, float64(m.Mentions[0].Score), 1e-6)
			return nil
		})
	})
	t.Run("a blob without a set is not found", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			_, err := GetMentions(tx, testRoot, "zz")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
}

func FuzzGetMentions(f *testing.F) {
	c, err := Open(f.TempDir(), 0)
	require.NoError(f, err)
	f.Cleanup(func() { c.Close() })
	f.Add([]byte(`{"v":"v1","at":[{"s":0,"e":10,"h":"abc"}],"m":[{"a":0,"k":"c:x","r":"X","c":0.5,"o":"model"}]}`))
	f.Add([]byte(`{`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		require.NoError(t, c.Tx(t.Context(), func(tx *Tx) error { return tx.PutRow("r", TableMention, "h", raw) }))
		require.NoError(t, c.View(t.Context(), func(tx *Tx) error {
			m, err := GetMentions(tx, "r", "h")
			if err == nil {
				assert.Equal(t, "h", m.Blob)
				assert.LessOrEqual(t, len(m.Mentions)+len(m.Atoms)+len(m.Chunks)+len(m.Edges), len(raw))
			}
			return nil
		}))
	})
}

func TestPutMentions(t *testing.T) {
	t.Run("stores the set under its blob", func(t *testing.T) {
		c := graphCat(t, func(tx *Tx) error { return PutMentions(tx, testRoot, sampleMentions) })
		read(t, c, func(tx *Tx) error {
			m, err := GetMentions(tx, testRoot, "h1")
			require.NoError(t, err)
			want := sampleMentions
			want.Root = testRoot
			assert.Equal(t, want, m)
			return nil
		})
	})
}

func TestScanAliases(t *testing.T) {
	t.Run("returns every alias with its canonical key", func(t *testing.T) {
		c := graphCat(t, func(tx *Tx) error {
			require.NoError(t, tx.PutRow(testRoot, TableAlias, "a", []byte("x")))
			return tx.PutRow(testRoot, TableAlias, "b", []byte("y"))
		})
		read(t, c, func(tx *Tx) error {
			m, err := ScanAliases(tx, testRoot)
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "x", "b": "y"}, m)
			return nil
		})
	})
}

func TestGetMeta(t *testing.T) {
	c := graphCat(t, func(tx *Tx) error { return PutMeta(tx, testRoot, "graph", `{"seg":"x"}`) })
	t.Run("reads a facet", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			v, err := GetMeta(tx, testRoot, "graph")
			require.NoError(t, err)
			assert.Equal(t, `{"seg":"x"}`, v)
			return nil
		})
	})
	t.Run("a missing facet is empty", func(t *testing.T) {
		read(t, c, func(tx *Tx) error {
			v, err := GetMeta(tx, testRoot, "none")
			require.NoError(t, err)
			assert.Equal(t, "", v)
			return nil
		})
	})
}

func TestPutMeta(t *testing.T) {
	t.Run("replaces a facet", func(t *testing.T) {
		c := graphCat(t, func(tx *Tx) error {
			require.NoError(t, PutMeta(tx, testRoot, "k", "1"))
			return PutMeta(tx, testRoot, "k", "2")
		})
		read(t, c, func(tx *Tx) error {
			v, err := GetMeta(tx, testRoot, "k")
			require.NoError(t, err)
			assert.Equal(t, "2", v)
			return nil
		})
	})
}
