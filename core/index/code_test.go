package index

import (
	"fmt"
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// put writes the project file p.
func put(t *testing.T, st store.Store, p, c string) {
	t.Helper()
	require.NoError(t, st.Write(ctx, p, []byte(c)))
}

// codeProject writes two Go packages, a main and a Markdown file into st and returns the layout the
// runs of the test share.
func codeProject(t *testing.T, st store.Store) db.Layout {
	t.Helper()
	put(t, st, "a/a.go", "package a\n\nfunc Alpha() { Beta() }\n\nfunc Beta() {}\n")
	put(t, st, "b/b.go", "package b\n\nfunc Gamma() {}\n")
	put(t, st, "README.md", "# not code\n")
	put(t, st, "main.go", "package main\n\nfunc main() { Alpha() }\n")
	return db.Layout{Store: st, Cache: t.TempDir()}
}

// newDB is a database on layout with nothing loaded.
func newDB(t *testing.T, layout db.Layout) *db.DB {
	t.Helper()
	d, err := db.New(nil)
	require.NoError(t, err)
	require.NoError(t, d.UseLayout(ctx, layout))
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// openWS opens the workspace of layout, closed when the test ends.
func openWS(t *testing.T, layout db.Layout) *knowledge.Workspace {
	t.Helper()
	ws, err := layout.OpenWorkspace(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ws.Close(ctx)) })
	return ws
}

// runCode runs indexCode on the whole project of layout.
func runCode(t *testing.T, layout db.Layout) (CodeReport, *db.DB) {
	t.Helper()
	ws, err := layout.OpenWorkspace(ctx)
	require.NoError(t, err)
	d := newDB(t, layout)
	rep, err := indexCode(ctx, d, ws, codeOptions{DefaultPipeline: catalog.PipelineCode, SymbolExclude: db.NewExcludeSet(true), ScanExclude: db.NewExcludeSet(false, db.DefaultJunkFilePatterns...),
		Accept: d.Supports, JournalPath: func(string) bool { return false }})
	require.NoError(t, err)
	require.NoError(t, ws.Close(ctx))
	return rep, d
}

// loaded is a database on layout with its index loaded.
func loaded(t *testing.T, layout db.Layout) *db.DB {
	t.Helper()
	d := newDB(t, layout)
	require.NoError(t, d.LoadIndex(ctx))
	return d
}

// where lists the files that declare name.
func where(d *db.DB, name string) []string {
	return d.Locations(name)
}

// version is the store version of p.
func version(t *testing.T, st store.Store, p string) string {
	t.Helper()
	e, err := st.Stat(ctx, p)
	require.NoError(t, err)
	return e.Version
}

func TestIndexCode(t *testing.T) {
	st := newStore(t)
	layout := codeProject(t, st)
	indexCodeCases(t, st, layout)
}

// indexCodeCases are the cases of TestIndexCode, in order, on one project.
func indexCodeCases(t *testing.T, st store.Store, layout db.Layout) {
	gob := layout.Index() + ".gob.index"
	delta := layout.Index() + ".delta"

	t.Run("first run is full", func(t *testing.T) {
		rep, _ := runCode(t, layout)
		assert.True(t, rep.Full)
		assert.Equal(t, "no index yet", rep.Reason)
		assert.True(t, rep.Saved)
		d := loaded(t, layout)
		assert.Equal(t, []string{"a/a.go"}, where(d, "Alpha"))
		assert.Equal(t, []string{"b/b.go"}, where(d, "Gamma"))
		assert.Empty(t, where(d, "README"), "only files with a grammar are code")
	})

	t.Run("nothing changed: nothing read, nothing parsed, nothing written", func(t *testing.T) {
		before := version(t, st, gob)
		rep, _ := runCode(t, layout)
		assert.False(t, rep.Full)
		assert.Equal(t, 0, rep.Scan.Hashed)
		assert.Equal(t, 0, rep.Parsed)
		assert.False(t, rep.Saved)
		assert.Equal(t, before, version(t, st, gob), "the index file was not rewritten")
	})

	t.Run("one file changed: only it is parsed", func(t *testing.T) {
		put(t, st, "b/b.go", "package b\n\nfunc Gamma() {}\n\nfunc Delta() {}\n")
		rep, _ := runCode(t, layout)
		assert.False(t, rep.Full)
		assert.Equal(t, 1, rep.Scan.Hashed)
		assert.Equal(t, 1, rep.Parsed)
		assert.True(t, rep.Saved)
		assert.True(t, rep.Delta, "a small change is a delta, not a new index")
		_, err := st.Stat(ctx, delta)
		assert.NoError(t, err, "the delta is in the store")
		d := loaded(t, layout)
		assert.Equal(t, []string{"b/b.go"}, where(d, "Delta"))
		assert.Equal(t, []string{"a/a.go"}, where(d, "Alpha"), "untouched files keep their nodes")
	})

	t.Run("a second database with a cache of its own sees the change", func(t *testing.T) {
		d := loaded(t, db.Layout{Store: st, Cache: t.TempDir()})
		assert.Equal(t, []string{"b/b.go"}, where(d, "Delta"))
	})

	t.Run("a moved file is its old path purged and the new path parsed", func(t *testing.T) {
		require.NoError(t, st.Move(ctx, "b/b.go", "c/renamed.go"))
		rep, _ := runCode(t, layout)
		assert.Equal(t, 1, rep.Moved)
		assert.Equal(t, 0, rep.Parsed, "counted as a move, not as a parse")
		d := loaded(t, layout)
		assert.Empty(t, where(d, "b/b.go"))
		assert.Equal(t, []string{"c/renamed.go"}, where(d, "Gamma"))
		assert.Equal(t, []string{"c/renamed.go"}, where(d, "Delta"))
	})

	t.Run("a deleted file is retracted", func(t *testing.T) {
		require.NoError(t, st.Delete(ctx, "main.go"))
		rep, _ := runCode(t, layout)
		assert.Equal(t, 1, rep.Purged)
		d := loaded(t, layout)
		assert.Empty(t, where(d, "main"))
	})

	t.Run("incremental result equals a from-scratch index", func(t *testing.T) {
		inc := loaded(t, layout)
		full := newDB(t, layout)
		require.NoError(t, full.Index(ctx, ""))
		for _, name := range []string{"Alpha", "Beta", "Gamma", "Delta", "main"} {
			assert.Equal(t, full.Locations(name), inc.Locations(name), name)
		}
		_, incEdges := inc.Size()
		_, fullEdges := full.Size()
		assert.Equal(t, fullEdges, incEdges)
	})

	t.Run("a lost index forces a full run", func(t *testing.T) {
		require.NoError(t, st.Delete(ctx, gob))
		rep, _ := runCode(t, layout)
		assert.True(t, rep.Full)
	})

	t.Run("an unreadable index forces a full run that rewrites it", func(t *testing.T) {
		put(t, st, gob, "not an index")
		rep, _ := runCode(t, layout)
		assert.True(t, rep.Full)
		assert.Contains(t, rep.Reason, "index unusable: ")
		d := loaded(t, layout)
		assert.Equal(t, []string{"a/a.go"}, where(d, "Alpha"))
	})

	t.Run("several deltas accumulate and still equal a from-scratch index", func(t *testing.T) {
		put(t, st, "a/a.go", "package a\n\nfunc Alpha() { Beta(); Gamma() }\n\nfunc Beta() {}\n\nfunc Zeta() {}\n")
		runCode(t, layout)
		put(t, st, "a/a.go", "package a\n\nfunc Alpha() {}\n\nfunc Beta() {}\n\nfunc Zeta() {}\n")
		rep, _ := runCode(t, layout)
		assert.True(t, rep.Delta)
		inc := loaded(t, layout)
		full := newDB(t, layout)
		require.NoError(t, full.Index(ctx, ""))
		_, incEdges := inc.Size()
		_, fullEdges := full.Size()
		assert.Equal(t, fullEdges, incEdges)
		assert.ElementsMatch(t, full.ListName(ctx, ""), inc.ListName(ctx, ""))
	})

	t.Run("the delta is compacted into a new index past the threshold", func(t *testing.T) {
		for i := 0; i < 70; i++ {
			put(t, st, fmt.Sprintf("many/f%d.go", i), fmt.Sprintf("package many\n\nfunc F%d() {}\n", i))
		}
		rep, _ := runCode(t, layout)
		assert.True(t, rep.Compacted, "70 changed files exceed the delta limit")
		_, err := st.Stat(ctx, delta)
		assert.ErrorIs(t, err, store.ErrNotFound, "a new base removes the delta")
		d := loaded(t, layout)
		assert.Equal(t, []string{"many/f69.go"}, where(d, "F69"))
	})

	t.Run("a stale delta is ignored", func(t *testing.T) {
		put(t, st, "b/solo.go", "package b\n\nfunc Solo() {}\n")
		runCode(t, layout)
		raw, err := st.Read(ctx, delta)
		require.NoError(t, err)
		// a new full base is published (as a miner mutation does); the old delta must not be re-applied
		d := loaded(t, layout)
		require.NoError(t, d.SaveIndex(ctx))
		require.NoError(t, st.Write(ctx, delta, raw))
		d2 := loaded(t, layout)
		assert.Equal(t, []string{"b/solo.go"}, where(d2, "Solo"))
	})

	t.Run("an index of another folder does not count as current", func(t *testing.T) {
		ws := openWS(t, layout)
		d := newDB(t, layout)
		rep, err := indexCode(ctx, d, ws, codeOptions{Dir: "a", DefaultPipeline: catalog.PipelineCode, SymbolExclude: db.NewExcludeSet(true),
			ScanExclude: db.NewExcludeSet(false), Accept: d.Supports, JournalPath: func(string) bool { return false }})
		require.NoError(t, err)
		assert.True(t, rep.Full)
		assert.Equal(t, "index does not match the catalog", rep.Reason)
		assert.Equal(t, 1, rep.Parsed, "only the folder's own file")
	})
}

func TestIndexSig(t *testing.T) {
	st := newStore(t)
	layout := db.Layout{Store: st, Cache: t.TempDir()}
	d := newDB(t, layout)
	t.Run("no index has no signature", func(t *testing.T) {
		sig, err := indexSig(ctx, d, "")
		require.NoError(t, err)
		assert.Equal(t, "", sig)
	})
	t.Run("an index is signed with the parser version and the folder", func(t *testing.T) {
		put(t, st, layout.Index()+".gob.index", "x")
		sig, err := indexSig(ctx, d, "docs")
		require.NoError(t, err)
		assert.Equal(t, parserVersion+"|docs", sig)
		other, err := indexSig(ctx, d, "src")
		require.NoError(t, err)
		assert.NotEqual(t, sig, other)
	})
}

func TestGetSig(t *testing.T) {
	ws := openWS(t, db.Layout{Store: newStore(t), Cache: t.TempDir()})

	t.Run("a new workspace has no signature", func(t *testing.T) {
		sig, err := getSig(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, "", sig)
	})
	t.Run("reads the signature setSig wrote", func(t *testing.T) {
		require.NoError(t, setSig(ctx, ws, "code-v2|/p"))
		sig, err := getSig(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, "code-v2|/p", sig)
	})
}

func TestSetSig(t *testing.T) {
	ws := openWS(t, db.Layout{Store: newStore(t), Cache: t.TempDir()})

	root := func() catalog.Entry {
		var e catalog.Entry
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			var err error
			e, err = tx.GetEntry(ws.RootID, "")
			return err
		}))
		return e
	}
	t.Run("overwrites the signature and keeps the other attributes", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "")
			if err != nil {
				return err
			}
			if e.Attrs == nil {
				e.Attrs = map[string]string{}
			}
			e.Attrs["other"] = "kept"
			return tx.UpdateEntry(e)
		}))
		require.NoError(t, setSig(ctx, ws, "one"))
		require.NoError(t, setSig(ctx, ws, "two"))
		e := root()
		assert.Equal(t, "two", e.Attrs["index_sig"])
		assert.Equal(t, "kept", e.Attrs["other"])
	})
}
