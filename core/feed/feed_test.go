package feed_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

var ctx = context.Background()

// newStore is a store/local store of a fresh temporary folder, closed when
// the test ends.
func newStore(t testing.TB) store.Store {
	t.Helper()
	return folderStore(t, t.TempDir())
}

// folderStore is the store/local store of the folder dir, closed when the
// test ends.
func folderStore(t testing.TB, dir string) store.Store {
	t.Helper()
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	return st
}

// openOn opens the workspace of st with the cache folder cache, closed when the test ends.
func openOn(t testing.TB, st store.Store, cache string) *knowledge.Workspace {
	t.Helper()
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", cache)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close(ctx) })
	return ws
}

// openWS opens an empty workspace on a local store.
func openWS(t testing.TB) *knowledge.Workspace {
	t.Helper()
	return openOn(t, newStore(t), t.TempDir())
}

// workspace holds one folder of n ingested atoms at the given level, with the mention sets the graph build derives.
func workspace(t testing.TB, n int, level string) *knowledge.Workspace {
	t.Helper()
	ws := openWS(t)
	_, err := (&ingest.Ingester{WS: ws}).CreateDoc(ctx, "docs", ingest.Doc{Origin: "a", Atoms: atomsOf(n)})
	require.NoError(t, err)
	require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Level: level}))
	return ws
}

// atomsOf are n distinct atoms of a lease.
func atomsOf(n int) []ingest.Atom {
	var atoms []ingest.Atom
	for i := 0; i < n; i++ {
		atoms = append(atoms, ingest.Atom{Text: fmt.Sprintf("Der Vermieter muss die Wohnung %d uebergeben und der Mieter zahlt die Miete.", i)})
	}
	return atoms
}

// build runs the graph build of the workspace at the levels of its folders.
func build(t testing.TB, ws *knowledge.Workspace) graph.Report {
	t.Helper()
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)
	rep, err := graph.Build(ctx, ws, graph.Options{Engine: eng, Level: levels.Of})
	require.NoError(t, err)
	return rep
}

func TestIsTestFile(t *testing.T) {
	for p, want := range map[string]bool{
		"src/calc_test.go":    true,
		"web/app.test.ts":     true,
		"tests/test_calc.py":  true,
		"src/calc.go":         false,
		"docs/testing.md":     false,
		"src/contest/calc.go": false,
	} {
		t.Run(p, func(t *testing.T) {
			assert.Equal(t, want, feed.IsTestFile(p))
		})
	}
}

func TestListAtom(t *testing.T) {
	ws := workspace(t, 4, catalog.LevelStruct)
	build(t, ws)
	all, err := feed.ListAtom(ctx, ws, model.AtomFilter{})
	require.NoError(t, err)
	require.Len(t, all, 4)

	t.Run("the export is the catalog's atoms with hash, path and line", func(t *testing.T) {
		for i, a := range all {
			assert.Equal(t, ents.HashView(ents.ViewOf(strings.TrimSpace(a.Text))), a.Hash, "the hash is the identity ingest knows")
			assert.Equal(t, "docs/a.md", a.Path)
			assert.Equal(t, 1+2*i, a.Line, "atoms are separated by a blank line")
			assert.Contains(t, a.Text, fmt.Sprintf("Wohnung %d", i))
		}
	})
	t.Run("a prefix outside the documents exports nothing", func(t *testing.T) {
		none, err := feed.ListAtom(ctx, ws, model.AtomFilter{Prefix: "other"})
		require.NoError(t, err)
		assert.Empty(t, none)
	})
	t.Run("head only exports the folders with the head flag", func(t *testing.T) {
		heads, err := feed.ListAtom(ctx, ws, model.AtomFilter{HeadOnly: true})
		require.NoError(t, err)
		assert.Empty(t, heads, "no folder has the head flag")
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Head: catalog.HeadOn}))
		heads, err = feed.ListAtom(ctx, ws, model.AtomFilter{HeadOnly: true})
		require.NoError(t, err)
		assert.Len(t, heads, 4)
	})
	t.Run("the head of nested folders", func(t *testing.T) {
		ws := openWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
		putDoc(t, ws, "docs/a.md", "alpha. beta.", map[string][2]int{"ha": {0, 6}, "hb": {7, 12}})
		putDoc(t, ws, "docs/b.md", "alpha. gamma.", map[string][2]int{"ha": {0, 6}, "hg": {7, 13}}) // shares the atom ha
		putDoc(t, ws, "other/c.md", "delta.", map[string][2]int{"hd": {0, 6}})
		head := func(t *testing.T) []model.Atom {
			t.Helper()
			w, err := feed.ListAtom(ctx, ws, model.AtomFilter{HeadOnly: true})
			require.NoError(t, err)
			return w
		}

		t.Run("the flag is inherited by the files below and only by them", func(t *testing.T) {
			require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Head: catalog.HeadOn}))
			w := head(t)
			assert.ElementsMatch(t, []string{"ha", "hb", "hg"}, hashesOf(w), "ha is one atom for two documents; other/ has no flag")
			assert.Equal(t, "alpha.", w[0].Text, "the text is the atom's bytes")
		})
		t.Run("a folder below that switches it off again is left out", func(t *testing.T) {
			require.NoError(t, ws.UpdateAttrs(ctx, "docs/sub", knowledge.Attrs{Head: catalog.HeadOff}))
			putDoc(t, ws, "docs/sub/d.md", "eps.", map[string][2]int{"he": {0, 4}})
			assert.NotContains(t, hashesOf(head(t)), "he")
		})
		t.Run("deleting a document leaves the atoms the other one still holds", func(t *testing.T) {
			_, err := ws.Delete(ctx, "docs/a.md")
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"ha", "hg"}, hashesOf(head(t)), "hb: its only document is gone")
		})
	})
}

// putDoc stores a document and gives it a mention set with the given atoms (as the graph build would).
func putDoc(t *testing.T, ws *knowledge.Workspace, p, text string, atoms map[string][2]int) {
	t.Helper()
	r, err := ws.Put(ctx, p, []byte(text), "1")
	require.NoError(t, err)
	ms := catalog.MentionSet{Blob: r.Blob, Version: "t", Path: p}
	for h, se := range atoms {
		ms.Atoms = append(ms.Atoms, catalog.AtomRef{Start: se[0], End: se[1], Hash: h})
	}
	// A map has no order, a document's atoms do: they are in reading order, as the graph build writes them.
	sort.Slice(ms.Atoms, func(i, j int) bool { return ms.Atoms[i].Start < ms.Atoms[j].Start })
	require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMentions(tx, ws.RootID, ms) }))
}

func TestRefsOf(t *testing.T) {
	ws := workspace(t, 4, catalog.LevelStruct)
	_, err := (&ingest.Ingester{WS: ws}).CreateDoc(ctx, "more", ingest.Doc{Origin: "b", Atoms: atomsOf(2)})
	require.NoError(t, err)
	build(t, ws)
	all, err := feed.ListAtom(ctx, ws, model.AtomFilter{})
	require.NoError(t, err)

	t.Run("an atom two documents hold is exported once", func(t *testing.T) {
		assert.Len(t, all, 4)
	})
	t.Run("after and limit page the export", func(t *testing.T) {
		page, err := feed.ListAtom(ctx, ws, model.AtomFilter{After: all[1].Hash, Limit: 1})
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, all[2].Hash, page[0].Hash)
	})
	t.Run("the last page ends with the last atom", func(t *testing.T) {
		page, err := feed.ListAtom(ctx, ws, model.AtomFilter{After: all[2].Hash})
		require.NoError(t, err)
		assert.Equal(t, all[3:], page)
	})
	t.Run("after an unknown hash nothing is left", func(t *testing.T) {
		page, err := feed.ListAtom(ctx, ws, model.AtomFilter{After: "unknown"})
		require.NoError(t, err)
		assert.Empty(t, page)
	})
}

func TestBlobLevels(t *testing.T) {
	ws := workspace(t, 2, catalog.LevelEnts)
	build(t, ws)
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)

	t.Run("every blob of a deriving pipeline has the level of its folder", func(t *testing.T) {
		got, err := feed.BlobLevels(ctx, ws, levels.Of)
		require.NoError(t, err)
		require.Len(t, got, 1)
		for _, l := range got {
			assert.Equal(t, catalog.LevelEnts, l)
		}
	})
	t.Run("an unknown level is an error", func(t *testing.T) {
		_, err := feed.BlobLevels(ctx, ws, func(string) string { return "loud" })
		assert.ErrorContains(t, err, `unknown level "loud"`)
	})
}
