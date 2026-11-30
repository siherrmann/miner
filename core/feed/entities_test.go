package feed_test

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// vermieter is one "person" span on the word Vermieter of every pending atom.
func vermieter(pend []model.Atom) []feed.AtomEntities {
	var items []feed.AtomEntities
	for _, a := range pend {
		i := strings.Index(a.Text, "Vermieter")
		items = append(items, feed.AtomEntities{Hash: a.Hash, Spans: []feed.Span{{Start: i, End: i + len("Vermieter"), Label: "person", Score: 0.9}}})
	}
	return items
}

// openEntities is a workspace of n atoms at level ents whose graph build listed them as open for the extractor ext1.
func openEntities(t testing.TB, n int) (*knowledge.Workspace, []model.Atom) {
	t.Helper()
	ws := workspace(t, n, catalog.LevelEnts)
	require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
	build(t, ws)
	pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
	require.NoError(t, err)
	return ws, pend
}

func TestCachePrefix(t *testing.T) {
	t.Run("one signature has one prefix", func(t *testing.T) {
		assert.Equal(t, feed.CachePrefix("ext1"), feed.CachePrefix("ext1"))
	})
	t.Run("another signature has another prefix", func(t *testing.T) {
		assert.NotEqual(t, feed.CachePrefix("ext1"), feed.CachePrefix("ext2"))
	})
	t.Run("twelve hex digits and a slash", func(t *testing.T) {
		assert.Regexp(t, `^[0-9a-f]{12}/$`, feed.CachePrefix(""))
	})
}

func TestGetEntity(t *testing.T) {
	ws := workspace(t, 1, catalog.LevelEnts)

	t.Run("none before an extractor is named", func(t *testing.T) {
		sig, err := feed.GetEntity(ctx, ws)
		require.NoError(t, err)
		assert.Empty(t, sig)
	})
	t.Run("the extractor in use", func(t *testing.T) {
		require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
		sig, err := feed.GetEntity(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, "ext1", sig)
	})
}

func TestUpdateEntity(t *testing.T) {
	ws := workspace(t, 3, catalog.LevelEnts)

	t.Run("no extractor in use: grammar only, nothing is open", func(t *testing.T) {
		rep := build(t, ws)
		assert.Zero(t, rep.Pub.OpenAtoms)
	})
	t.Run("an extractor makes the next build list every atom as open", func(t *testing.T) {
		require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
		rep := build(t, ws)
		assert.Equal(t, 3, rep.Pub.OpenAtoms)
	})
	t.Run("the empty signature switches back to grammar entities", func(t *testing.T) {
		require.NoError(t, feed.UpdateEntity(ctx, ws, ""))
		sig, err := feed.GetEntity(ctx, ws)
		require.NoError(t, err)
		assert.Empty(t, sig)
		rep := build(t, ws)
		assert.Zero(t, rep.Pub.OpenAtoms)
	})
}

func TestLookupSpans(t *testing.T) {
	ws := workspace(t, 1, catalog.LevelEnts)
	spans := map[string][]feed.Span{"h1": {{Start: 1, End: 4, Label: "person", Score: 0.5}}, "h2": {}}
	require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return feed.StoreSpans(tx, ws.RootID, "ext1", spans) }))
	lookup := func(sig string, hashes ...string) map[string][]feed.Span {
		var got map[string][]feed.Span
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			var err error
			got, err = feed.LookupSpans(tx, ws.RootID, sig, hashes)
			return err
		}))
		return got
	}

	t.Run("the cached spans of the signature, an atom without entities has an empty list", func(t *testing.T) {
		assert.Equal(t, spans, lookup("ext1", "h1", "h2"))
	})
	t.Run("hashes the cache does not hold are left out", func(t *testing.T) {
		assert.Equal(t, map[string][]feed.Span{"h2": {}}, lookup("ext1", "h2", "h3"))
	})
	t.Run("another signature holds nothing", func(t *testing.T) {
		assert.Empty(t, lookup("ext2", "h1", "h2"))
	})
	t.Run("a row that does not decode is no answer", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.PutRow(ws.RootID, catalog.TableAtom, feed.CachePrefix("ext1")+"bad", []byte("{"))
		}))
		assert.Empty(t, lookup("ext1", "bad"))
	})
}

func TestStoreSpans(t *testing.T) {
	ws := workspace(t, 1, catalog.LevelEnts)
	store := func(spans map[string][]feed.Span) error {
		return ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return feed.StoreSpans(tx, ws.RootID, "ext1", spans) })
	}

	t.Run("a stored span is looked up as it was", func(t *testing.T) {
		require.NoError(t, store(map[string][]feed.Span{"h": {{Start: 0, End: 2, Label: "org", Score: 0.25}}}))
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			got, err := feed.LookupSpans(tx, ws.RootID, "ext1", []string{"h"})
			assert.Equal(t, map[string][]feed.Span{"h": {{Start: 0, End: 2, Label: "org", Score: 0.25}}}, got)
			return err
		}))
	})
	t.Run("a score that is not a number is an error, not an empty row", func(t *testing.T) {
		err := store(map[string][]feed.Span{"h": {{Start: 0, End: 2, Score: float32(math.NaN())}}})
		assert.ErrorContains(t, err, "atom h")
	})
}

func TestCreateEntity(t *testing.T) {
	ws, pend := openEntities(t, 3)
	require.Len(t, pend, 3)

	t.Run("the entities come in and the next build weaves them into the graph", func(t *testing.T) {
		n, err := feed.CreateEntity(ctx, ws, "ext1", vermieter(pend))
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		rep := build(t, ws)
		assert.Zero(t, rep.Pub.OpenAtoms)
		var found bool
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetRow(ws.RootID, catalog.TableEntity, "c:vermieter")
			found = err == nil
			return nil
		}))
		assert.True(t, found, "the entity of the extractor is in the graph")
	})
	t.Run("an empty span is refused", func(t *testing.T) {
		_, err := feed.CreateEntity(ctx, ws, "ext1", []feed.AtomEntities{{Hash: "h", Spans: []feed.Span{{Start: 3, End: 3}}}})
		assert.ErrorContains(t, err, "empty or negative")
	})
	t.Run("a negative span is refused", func(t *testing.T) {
		_, err := feed.CreateEntity(ctx, ws, "ext1", []feed.AtomEntities{{Hash: "h", Spans: []feed.Span{{Start: -1, End: 3}}}})
		assert.ErrorContains(t, err, "empty or negative")
	})
	t.Run("a score that is not finite is refused", func(t *testing.T) {
		for _, s := range []float32{float32(math.NaN()), float32(math.Inf(1))} {
			_, err := feed.CreateEntity(ctx, ws, "ext1", []feed.AtomEntities{{Hash: "h", Spans: []feed.Span{{Start: 0, End: 3, Score: s}}}})
			assert.ErrorContains(t, err, "score")
		}
	})
	t.Run("entities need the signature of their extractor", func(t *testing.T) {
		_, err := feed.CreateEntity(ctx, ws, "", nil)
		assert.ErrorContains(t, err, "signature")
	})
	t.Run("the signature becomes the extractor in use", func(t *testing.T) {
		_, err := feed.CreateEntity(ctx, ws, "ext9", nil)
		require.NoError(t, err)
		sig, err := feed.GetEntity(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, "ext9", sig)
	})
}

// FuzzPutEntities checks that spans an extractor hands in are refused or stored and come back as they went in, without a panic.
func FuzzCreateEntity(f *testing.F) {
	ws := workspace(f, 1, catalog.LevelEnts)
	f.Add("h", 0, 9, "person", float32(0.9))
	f.Add("h", 3, 3, "", float32(0))
	f.Add("", -1, 3, "org", float32(1))
	f.Add("h", 0, 2, "x", float32(math.NaN()))
	f.Fuzz(func(t *testing.T, hash string, start, end int, label string, score float32) {
		sp := feed.Span{Start: start, End: end, Label: label, Score: score}
		n, err := feed.CreateEntity(ctx, ws, "fuzz", []feed.AtomEntities{{Hash: hash, Spans: []feed.Span{sp}}})
		if err != nil {
			return
		}
		require.Equal(t, 1, n)
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			got, err := feed.LookupSpans(tx, ws.RootID, "fuzz", []string{hash})
			require.Len(t, got[hash], 1)
			assert.Equal(t, start, got[hash][0].Start)
			assert.Equal(t, end, got[hash][0].End)
			assert.Equal(t, score, got[hash][0].Score)
			return err
		}))
	})
}

func TestStoreWanted(t *testing.T) {
	ws := workspace(t, 1, catalog.LevelEnts)
	require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
	store := func(blob string, views map[string]string) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return feed.StoreWanted(tx, ws.RootID, blob, "docs/x.md", views) }))
	}

	t.Run("the views are the open atoms", func(t *testing.T) {
		store("b1", map[string]string{"h1": "eins", "h2": "zwei"})
		pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
		require.NoError(t, err)
		assert.ElementsMatch(t, []model.Atom{{Hash: "h1", Text: "eins", Path: "docs/x.md"}, {Hash: "h2", Text: "zwei", Path: "docs/x.md"}}, pend)
	})
	t.Run("a new list replaces the old one of the blob", func(t *testing.T) {
		store("b1", map[string]string{"h3": "drei"})
		pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
		require.NoError(t, err)
		assert.Equal(t, []model.Atom{{Hash: "h3", Text: "drei", Path: "docs/x.md"}}, pend)
	})
}

func TestDropWanted(t *testing.T) {
	ws := workspace(t, 1, catalog.LevelEnts)
	require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
	require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if err := feed.StoreWanted(tx, ws.RootID, "b1", "docs/x.md", map[string]string{"h1": "eins"}); err != nil {
			return err
		}
		return feed.StoreWanted(tx, ws.RootID, "b2", "docs/y.md", map[string]string{"h2": "zwei"})
	}))

	t.Run("only the list of the blob goes", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return feed.DropWanted(tx, ws.RootID, "b1") }))
		pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
		require.NoError(t, err)
		assert.Equal(t, []model.Atom{{Hash: "h2", Text: "zwei", Path: "docs/y.md"}}, pend)
	})
	t.Run("a blob without a list is no error", func(t *testing.T) {
		assert.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return feed.DropWanted(tx, ws.RootID, "none") }))
	})
}

func TestListEntity(t *testing.T) {
	ws, pend := openEntities(t, 3)

	t.Run("the open atoms with the text the extractor reads", func(t *testing.T) {
		require.Len(t, pend, 3)
		assert.Contains(t, pend[0].Text, "Vermieter")
		assert.Equal(t, "docs/a.md", pend[0].Path)
	})
	t.Run("the limit caps the list", func(t *testing.T) {
		got, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1", Limit: 2})
		require.NoError(t, err)
		assert.Equal(t, pend[:2], got)
	})
	t.Run("the open atoms are known for the extractor in use only", func(t *testing.T) {
		_, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext2"})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("atoms with entities are no longer pending", func(t *testing.T) {
		_, err := feed.CreateEntity(ctx, ws, "ext1", vermieter(pend[:1]))
		require.NoError(t, err)
		got, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
		require.NoError(t, err)
		assert.Equal(t, pend[1:], got)
	})
}

func TestIsWanted(t *testing.T) {
	for key, want := range map[string]bool{
		"want/blob/atom":                  true,
		feed.CachePrefix("ext1") + "atom": false,
		"wanted":                          false,
		"":                                false,
	} {
		t.Run(key, func(t *testing.T) {
			assert.Equal(t, want, feed.IsWanted(key))
		})
	}
}
