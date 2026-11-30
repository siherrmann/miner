package ingest

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/retr"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

// bowEmb is a model-free embedder: a hashed bag of words.
type bowEmb struct{ dim int }

func (bowEmb) Sig() string { return "bow" }
func (e bowEmb) vec(t string) []float32 {
	v := make([]float32, e.dim)
	for _, w := range retr.Tokens(t) {
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%uint32(e.dim)]++
	}
	var n float64
	for _, x := range v {
		n += float64(x * x)
	}
	if n == 0 {
		v[0], n = 1, 1
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(n))
	}
	return v
}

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

// openOn opens an empty workspace on st, closed when the test ends.
func openOn(t testing.TB, st store.Store) *knowledge.Workspace {
	t.Helper()
	ws, err := knowledge.Open(t.Context(), st, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	// The test's context has ended when cleanups run.
	t.Cleanup(func() { _ = ws.Close(context.Background()) })
	return ws
}

// openWS opens an empty workspace on a local store.
func openWS(t testing.TB) *knowledge.Workspace {
	t.Helper()
	return openOn(t, newStore(t))
}

func docs() []Doc {
	return []Doc{
		{Origin: "tickets/1", Meta: map[string]string{"title": "Login broken"}, Atoms: []Atom{
			{Text: "The login page returns a 500 error after the password reset."},
			{Text: "Workaround: clear the session cookie and sign in again.", Meta: map[string]string{"kind": "workaround"}},
		}},
		{Origin: "tickets/2", Atoms: []Atom{
			{Text: "Invoices are rounded to full cents before the tax is added."},
			{Text: "Workaround: clear the session cookie and sign in again."}, // the same atom text as in ticket 1
		}},
	}
}

func TestDocPath(t *testing.T) {
	t.Run("adds the md extension under the scope", func(t *testing.T) {
		p, err := docPath("support", "tickets/1")
		require.NoError(t, err)
		assert.Equal(t, "support/tickets/1.md", p)
	})
	t.Run("keeps an md extension in any case", func(t *testing.T) {
		p, err := docPath("", "Notes.MD")
		require.NoError(t, err)
		assert.Equal(t, "Notes.MD", p)
	})
	t.Run("trims slashes of scope and origin", func(t *testing.T) {
		p, err := docPath("/support/", "/a/")
		require.NoError(t, err)
		assert.Equal(t, "support/a.md", p)
	})
	t.Run("refuses an empty origin", func(t *testing.T) {
		_, err := docPath("support", "/")
		assert.Error(t, err)
	})
	t.Run("refuses an origin leaving the scope", func(t *testing.T) {
		_, err := docPath("support", "../x")
		assert.Error(t, err)
	})
}

func FuzzDocPath(f *testing.F) {
	for _, s := range [][2]string{{"support", "tickets/1"}, {"", "Notes.MD"}, {"/support/", "/a/"}, {"support", "/"}, {"support", "../x"}, {"a", "b/../../c"}} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, scope, origin string) {
		p, err := docPath(scope, origin)
		if err != nil {
			return
		}
		c, err := knowledge.Clean(p)
		require.NoError(t, err)
		assert.Equal(t, c, p, "the path is clean")
		assert.NotContains(t, "/"+p+"/", "/../")
		if sc, err := knowledge.Clean(strings.Trim(scope, "/")); err == nil && sc != "" && !strings.Contains("/"+sc+"/", "/../") {
			assert.True(t, strings.HasPrefix(p, sc+"/"), "the document stays in its scope")
		}
		assert.LessOrEqual(t, len(p), len(scope)+len(origin)+4)
	})
}

func TestEqualMeta(t *testing.T) {
	t.Run("same pairs are equal", func(t *testing.T) {
		assert.True(t, equalMeta(map[string]string{"a": "1"}, map[string]string{"a": "1"}))
	})
	t.Run("nil and empty are equal", func(t *testing.T) {
		assert.True(t, equalMeta(nil, map[string]string{}))
	})
	t.Run("a different value differs", func(t *testing.T) {
		assert.False(t, equalMeta(map[string]string{"a": "1"}, map[string]string{"a": "2"}))
	})
	t.Run("a different key differs", func(t *testing.T) {
		assert.False(t, equalMeta(map[string]string{"a": ""}, map[string]string{"b": ""}))
	})
	t.Run("a different size differs", func(t *testing.T) {
		assert.False(t, equalMeta(map[string]string{"a": "1"}, nil))
	})
}

func TestCompose(t *testing.T) {
	vec := []float32{1, 2}
	spans := []feed.Span{{Start: 0, End: 3, Label: "x"}}
	d := Doc{Atoms: []Atom{{Text: "  first atom "}, {Text: " \n "}, {Text: "second\tatom", Vector: vec, Entities: spans, Meta: map[string]string{"k": "v"}}}}
	data, atoms, rows, gv, skipped := compose(d)
	t.Run("joins the atoms with a blank line", func(t *testing.T) {
		assert.Equal(t, "first atom\n\nsecond\tatom", string(data))
	})
	t.Run("every atom is a byte range of the blob", func(t *testing.T) {
		require.Len(t, atoms, 2)
		assert.Equal(t, "first atom", string(data[atoms[0].Start:atoms[0].End]))
		assert.Equal(t, "second\tatom", string(data[atoms[1].Start:atoms[1].End]))
		assert.Equal(t, 1, atoms[1].K)
		assert.Equal(t, hashOf("second atom"), atoms[1].Hash)
	})
	t.Run("skips empty atoms", func(t *testing.T) {
		assert.Equal(t, 1, skipped)
	})
	t.Run("keeps metadata, vector and entities with their atom", func(t *testing.T) {
		require.Len(t, rows, 2)
		assert.Equal(t, "v", rows[1].Meta["k"])
		require.Len(t, gv, 2)
		assert.Nil(t, gv[0].vec)
		assert.Equal(t, vec, gv[1].vec)
		assert.Equal(t, spans, gv[1].spans)
		assert.Equal(t, rows[1].Hash, gv[1].hash)
	})
}

func FuzzCompose(f *testing.F) {
	for _, d := range docs() {
		var ts []string
		for _, a := range d.Atoms {
			ts = append(ts, a.Text)
		}
		f.Add(strings.Join(ts, "\x00"))
	}
	f.Add("  first atom \x00 \n \x00second\tatom")
	f.Fuzz(func(t *testing.T, joined string) {
		var d Doc
		for _, s := range strings.Split(joined, "\x00") {
			d.Atoms = append(d.Atoms, Atom{Text: s})
		}
		data, atoms, rows, gv, skipped := compose(d)
		assert.Equal(t, len(d.Atoms), len(atoms)+skipped)
		assert.Len(t, rows, len(atoms))
		assert.Len(t, gv, len(atoms))
		assert.LessOrEqual(t, len(data), len(joined)+2*len(d.Atoms))
		for _, a := range atoms {
			require.True(t, 0 <= a.Start && a.Start <= a.End && a.End <= len(data))
			assert.Equal(t, strings.TrimSpace(string(data[a.Start:a.End])), string(data[a.Start:a.End]))
		}
	})
}

func TestIngester_publisher(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	t.Run("without an extractor the signature is empty", func(t *testing.T) {
		pub, err := g.publisher(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "", pub.Sig)
		assert.Same(t, ws, pub.WS)
	})
	t.Run("takes the extractor in use", func(t *testing.T) {
		require.NoError(t, feed.UpdateEntity(t.Context(), ws, "ner"))
		pub, err := g.publisher(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "ner", pub.Sig)
	})
}

func TestIngester_put(t *testing.T) {
	t.Run("stores vectors and entities once per hash", func(t *testing.T) {
		ws := openWS(t)
		g := &Ingester{WS: ws, VectorSig: "bow", EntitiesSig: "ner"}
		h := hashOf("a")
		gv := []given{
			{hash: h, vec: []float32{1, 0}, spans: []feed.Span{{Start: 0, End: 1, Label: "x"}}},
			{hash: h, vec: []float32{1, 0}},
			{hash: hashOf("b")},
		}
		require.NoError(t, g.put(t.Context(), gv))
		info, ok, err := feed.GetVector(t.Context(), ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "bow", info.Sig)
		assert.Equal(t, 2, info.Dim)
		sig, err := feed.GetEntity(t.Context(), ws)
		require.NoError(t, err)
		assert.Equal(t, "ner", sig)
	})
	t.Run("nothing given stores nothing", func(t *testing.T) {
		ws := openWS(t)
		g := &Ingester{WS: ws}
		require.NoError(t, g.put(t.Context(), []given{{hash: hashOf("a")}}))
		_, ok, err := feed.GetVector(t.Context(), ws)
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("vectors need the embedder's signature", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		assert.ErrorContains(t, g.put(t.Context(), []given{{hash: hashOf("a"), vec: []float32{1}}}), "vectors")
	})
	t.Run("entities need the extractor's signature", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		err := g.put(t.Context(), []given{{hash: hashOf("a"), spans: []feed.Span{{Start: 0, End: 1}}}})
		assert.ErrorContains(t, err, "entities")
	})
}

func TestIngester_readMeta(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	_, err := g.CreateDoc(t.Context(), "support", docs()...)
	require.NoError(t, err)
	t.Run("a document never ingested has no row", func(t *testing.T) {
		_, ok, err := g.readMeta(t.Context(), "support/none.md")
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("reads the row of an ingested document", func(t *testing.T) {
		m, ok, err := g.readMeta(t.Context(), "support/tickets/1.md")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "support", m.Scope)
		assert.Equal(t, "tickets/1", m.Origin)
		assert.Equal(t, "Login broken", m.Meta["title"])
		assert.Len(t, m.Atoms, 2)
	})
	t.Run("a broken row is an error", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(t.Context(), func(tx *catalog.Tx) error {
			return catalog.PutMeta(tx, ws.RootID, metaPrefix+"support/bad.md", "{")
		}))
		_, _, err := g.readMeta(t.Context(), "support/bad.md")
		assert.ErrorContains(t, err, "support/bad.md")
	})
}

func FuzzIngester_readMeta(f *testing.F) {
	f.Add(`{"scope":"support","origin":"tickets/1","meta":{"title":"x"},"atoms":[{"h":"ab","m":{"k":"v"}}]}`)
	f.Add(`{`)
	f.Add(`{"atoms":null}`)
	f.Add(`[]`)
	ws := openWS(f)
	g := &Ingester{WS: ws}
	f.Fuzz(func(t *testing.T, raw string) {
		require.NoError(t, ws.Cat.Tx(t.Context(), func(tx *catalog.Tx) error {
			return catalog.PutMeta(tx, ws.RootID, metaPrefix+"f.md", raw)
		}))
		m, ok, err := g.readMeta(t.Context(), "f.md")
		if err != nil || !ok {
			return
		}
		assert.LessOrEqual(t, len(m.Atoms), len(raw))
		assert.LessOrEqual(t, len(m.Meta), len(raw))
	})
}

func TestHashSet(t *testing.T) {
	t.Run("an atom text twice counts once", func(t *testing.T) {
		s := hashSet([]atomMeta{{Hash: "a"}, {Hash: "b"}, {Hash: "a"}})
		assert.Equal(t, map[string]bool{"a": true, "b": true}, s)
	})
	t.Run("no atoms is an empty set", func(t *testing.T) {
		assert.Empty(t, hashSet(nil))
	})
}

func TestIngester_scopeHashes(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	_, err := g.CreateDoc(t.Context(), "support", docs()...)
	require.NoError(t, err)
	t.Run("counts the documents holding each hash", func(t *testing.T) {
		hs, err := g.scopeHashes(t.Context(), "support")
		require.NoError(t, err)
		assert.Len(t, hs, 3)
		assert.Equal(t, 2, hs[hashOf("Workaround: clear the session cookie and sign in again.")])
	})
	t.Run("an empty scope has none", func(t *testing.T) {
		hs, err := g.scopeHashes(t.Context(), "other")
		require.NoError(t, err)
		assert.Empty(t, hs)
	})
}

func TestIngester_rows(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	_, err := g.CreateDoc(t.Context(), "a", Doc{Origin: "x", Atoms: []Atom{{Text: "outer"}}})
	require.NoError(t, err)
	_, err = g.CreateDoc(t.Context(), "a/b", Doc{Origin: "y", Atoms: []Atom{{Text: "inner"}}})
	require.NoError(t, err)
	t.Run("keys are the catalog paths", func(t *testing.T) {
		rs, err := g.rows(t.Context(), "a/b")
		require.NoError(t, err)
		require.Contains(t, rs, "a/b/y.md")
		assert.Equal(t, "y", rs["a/b/y.md"].Origin)
	})
	t.Run("a nested scope is not part of its parent scope", func(t *testing.T) {
		rs, err := g.rows(t.Context(), "/a/")
		require.NoError(t, err)
		assert.Len(t, rs, 1)
		assert.Contains(t, rs, "a/x.md")
	})
}

func TestIngester_CreateDoc(t *testing.T) {
	t.Run("the atoms are blobs of the store", func(t *testing.T) {
		st := newStore(t)
		ws := openOn(t, st)
		_, err := (&Ingester{WS: ws}).CreateDoc(t.Context(), "support", docs()...)
		require.NoError(t, err)
		hashes, err := ws.Blobs.List(t.Context())
		require.NoError(t, err)
		assert.NotEmpty(t, hashes)
		es, err := st.List(t.Context(), ".miner/knowledge/blobs", true)
		require.NoError(t, err)
		assert.NotEmpty(t, es)
	})
	t.Run("is idempotent and sees every change", func(t *testing.T) {
		ctx := t.Context()
		g := &Ingester{WS: openWS(t)}
		rep, err := g.CreateDoc(ctx, "support", docs()...)
		require.NoError(t, err)
		assert.Equal(t, Report{Docs: 2, Added: 2, AtomsNew: 3}, rep, "four atoms, one text twice: three hashes")

		rep, err = g.CreateDoc(ctx, "support", docs()...)
		require.NoError(t, err)
		assert.Equal(t, Report{Docs: 2, Unchanged: 2}, rep, "nothing is touched the second time")

		d := docs()
		d[1].Atoms[0].Text = "Invoices are rounded to full cents after the tax is added."
		rep, err = g.CreateDoc(ctx, "support", d...)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Replaced, "a changed atom replaces the document")
		assert.Equal(t, 1, rep.Unchanged)
		assert.Equal(t, 1, rep.AtomsNew)
		assert.Equal(t, 1, rep.AtomsGone)

		d[0].Meta = map[string]string{"title": "Login broken (fixed)"}
		rep, err = g.CreateDoc(ctx, "support", d...)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Replaced, "metadata alone is a change, too")
	})
	t.Run("counts empty atoms as skipped", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		rep, err := g.CreateDoc(t.Context(), "s", Doc{Origin: "o", Atoms: []Atom{{Text: "x"}, {Text: "  "}}})
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Skipped)
	})
	t.Run("refuses a document without a non-empty atom", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		_, err := g.CreateDoc(t.Context(), "s", Doc{Origin: "o", Atoms: []Atom{{Text: " "}}})
		assert.ErrorContains(t, err, "no non-empty atom")
	})
	t.Run("refuses an origin given twice", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		d := docs()
		d[1].Origin = "/" + d[0].Origin
		_, err := g.CreateDoc(t.Context(), "support", d...)
		assert.ErrorContains(t, err, "given twice")
	})
	t.Run("refuses an invalid origin", func(t *testing.T) {
		g := &Ingester{WS: openWS(t)}
		_, err := g.CreateDoc(t.Context(), "support", Doc{Origin: "../x", Atoms: []Atom{{Text: "x"}}})
		assert.Error(t, err)
	})
	// The atoms you give are the atoms of the catalog: graph.Build keeps them (it does not cut the blob again), the retrieval index reads them, and a hit is the atom byte for byte.
	t.Run("ingested atoms are retrievable", func(t *testing.T) {
		ctx := t.Context()
		ws := openWS(t)
		emb := bowEmb{dim: 64}
		// the vectors come with the atoms (made by whatever embedder the caller has; the library computes none)
		g := &Ingester{WS: ws, VectorSig: emb.Sig()}
		ds := docs()
		for i := range ds {
			for j := range ds[i].Atoms {
				ds[i].Atoms[j].Vector = emb.vec(ds[i].Atoms[j].Text)
			}
		}
		_, err := g.CreateDoc(ctx, "support", ds...)
		require.NoError(t, err)
		require.NoError(t, ws.UpdateAttrs(ctx, "support", knowledge.Attrs{Level: catalog.LevelEmbed}))

		eng, err := parser.NewEngine(nil)
		require.NoError(t, err)
		levels, err := ws.Levels(ctx)
		require.NoError(t, err)
		level := func(p string) string { return levels.Of(p) }
		_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: level})
		require.NoError(t, err)
		bl, err := feed.BlobLevels(ctx, ws, level)
		require.NoError(t, err)
		blobs := map[string]bool{}
		for h := range bl {
			blobs[h] = true
		}
		rep, err := retr.Build(ctx, ws, retr.BuildOptions{Blobs: blobs})
		require.NoError(t, err)
		assert.Equal(t, 3, rep.Vectors, "three different atom texts, one vector each")
		x, err := retr.Open(ctx, ws, retr.OpenOptions{})
		require.NoError(t, err)
		defer x.Close()

		res, err := x.Query(ctx, "How are invoices rounded?", retr.Options{K: 3, Vector: emb.vec("How are invoices rounded?"), VectorSig: emb.Sig()})
		require.NoError(t, err)
		require.NotEmpty(t, res.Atoms)
		assert.Equal(t, "Invoices are rounded to full cents before the tax is added.", res.Atoms[0].Text)
		assert.Equal(t, "support/tickets/2.md", res.Atoms[0].Path)

		// remove: the atom is not found any more after the index is rebuilt
		_, err = g.remove(ctx, "support", "tickets/2")
		require.NoError(t, err)
		_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: level})
		require.NoError(t, err)
		bl, err = feed.BlobLevels(ctx, ws, level)
		require.NoError(t, err)
		blobs = map[string]bool{}
		for h := range bl {
			blobs[h] = true
		}
		_, err = retr.Build(ctx, ws, retr.BuildOptions{Blobs: blobs})
		require.NoError(t, err)
		x2, err := retr.Open(ctx, ws, retr.OpenOptions{})
		require.NoError(t, err)
		defer x2.Close()
		res, err = x2.Query(ctx, "How are invoices rounded?", retr.Options{K: 3, Vector: emb.vec("How are invoices rounded?"), VectorSig: emb.Sig()})
		require.NoError(t, err)
		for _, a := range res.Atoms {
			assert.NotContains(t, a.Text, "Invoices")
		}
	})
}

func TestSameAtomMeta(t *testing.T) {
	a := []atomMeta{{Hash: "x", Meta: map[string]string{"k": "v"}}, {Hash: "y"}}
	t.Run("same atoms in the same order", func(t *testing.T) {
		assert.True(t, sameAtomMeta(a, []atomMeta{{Hash: "x", Meta: map[string]string{"k": "v"}}, {Hash: "y"}}))
	})
	t.Run("the order counts", func(t *testing.T) {
		assert.False(t, sameAtomMeta(a, []atomMeta{{Hash: "y"}, {Hash: "x", Meta: map[string]string{"k": "v"}}}))
	})
	t.Run("the metadata counts", func(t *testing.T) {
		assert.False(t, sameAtomMeta(a, []atomMeta{{Hash: "x"}, {Hash: "y"}}))
	})
	t.Run("the length counts", func(t *testing.T) {
		assert.False(t, sameAtomMeta(a, a[:1]))
	})
}

func TestIngester_sameBlob(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	h, err := ws.Blobs.Put(t.Context(), []byte("content"))
	require.NoError(t, err)
	t.Run("the same bytes", func(t *testing.T) {
		assert.True(t, g.sameBlob(t.Context(), h, []byte("content")))
	})
	t.Run("other bytes", func(t *testing.T) {
		assert.False(t, g.sameBlob(t.Context(), h, []byte("other")))
	})
}

func TestDiffCounts(t *testing.T) {
	t.Run("counts entered and left hashes", func(t *testing.T) {
		added, gone := diffCounts(map[string]int{"a": 1, "b": 2}, map[string]int{"b": 1, "c": 1, "d": 3})
		assert.Equal(t, 2, added)
		assert.Equal(t, 1, gone)
	})
	t.Run("an unchanged scope counts nothing", func(t *testing.T) {
		added, gone := diffCounts(map[string]int{"a": 1}, map[string]int{"a": 2})
		assert.Zero(t, added)
		assert.Zero(t, gone)
	})
}

func TestIngester_derive(t *testing.T) {
	t.Run("publishes the atoms and marks the structure derived", func(t *testing.T) {
		ws := openWS(t)
		g := &Ingester{WS: ws}
		data, atoms, _, _, _ := compose(docs()[0])
		res, err := ws.Put(t.Context(), "d.md", data, "")
		require.NoError(t, err)
		require.NoError(t, g.derive(t.Context(), "d.md", res.Blob, atoms))
		require.NoError(t, ws.Cat.View(t.Context(), func(tx *catalog.Tx) error {
			b, err := tx.GetBlob(ws.RootID, res.Blob)
			require.NoError(t, err)
			assert.Equal(t, "d.md", b.Derived["path"])
			assert.Equal(t, graph.OutlineVersion, b.Derived["outline"])
			return nil
		}))
		pub, err := g.publisher(t.Context())
		require.NoError(t, err)
		assert.True(t, pub.Has(t.Context(), ws.RootID, res.Blob))
	})
}

func TestIngester_markIngested(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	_, err := ws.Put(t.Context(), "d.md", []byte("x"), "")
	require.NoError(t, err)
	t.Run("marks the entry as handed in", func(t *testing.T) {
		require.NoError(t, g.markIngested(t.Context(), "d.md"))
		require.NoError(t, ws.Cat.View(t.Context(), func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "d.md")
			require.NoError(t, err)
			assert.Equal(t, catalog.OriginIngest, e.Attrs[catalog.AttrOrigin])
			return nil
		}))
	})
	t.Run("a second mark is a no-op", func(t *testing.T) {
		assert.NoError(t, g.markIngested(t.Context(), "d.md"))
	})
	t.Run("a missing entry is an error", func(t *testing.T) {
		assert.ErrorIs(t, g.markIngested(t.Context(), "none.md"), catalog.ErrNotFound)
	})
}

func TestIngester_ensureScope(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	pipelineEvents := func(t *testing.T) int {
		evs, err := ws.Events(t.Context(), catalog.EventFilter{Op: "pipeline"})
		require.NoError(t, err)
		return len(evs)
	}
	t.Run("creates a knowledge folder", func(t *testing.T) {
		require.NoError(t, g.ensureScope(t.Context(), "/support/"))
		require.NoError(t, ws.Cat.View(t.Context(), func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "support")
			require.NoError(t, err)
			assert.Equal(t, catalog.PipelineKnowledge, e.PipelineEff)
			return nil
		}))
	})
	t.Run("a knowledge folder is left alone", func(t *testing.T) {
		n := pipelineEvents(t)
		require.NoError(t, g.ensureScope(t.Context(), "support"))
		assert.Equal(t, n, pipelineEvents(t))
	})
	t.Run("the empty scope is the root", func(t *testing.T) {
		require.NoError(t, g.ensureScope(t.Context(), ""))
		require.NoError(t, ws.Cat.View(t.Context(), func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "")
			require.NoError(t, err)
			assert.Equal(t, catalog.PipelineKnowledge, e.PipelineEff)
			return nil
		}))
	})
}

func TestIngester_ListDoc(t *testing.T) {
	g := &Ingester{WS: openWS(t)}
	d := docs()
	_, err := g.CreateDoc(t.Context(), "support", d[1], d[0])
	require.NoError(t, err)
	t.Run("lists the origins sorted", func(t *testing.T) {
		os, err := g.ListDoc(t.Context(), "support")
		require.NoError(t, err)
		assert.Equal(t, []string{"tickets/1", "tickets/2"}, os)
	})
	t.Run("an unknown scope has none", func(t *testing.T) {
		os, err := g.ListDoc(t.Context(), "other")
		require.NoError(t, err)
		assert.Empty(t, os)
	})
}

func TestIngester_remove(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	_, err := g.CreateDoc(t.Context(), "support", docs()...)
	require.NoError(t, err)
	t.Run("an origin that is not there is skipped", func(t *testing.T) {
		rep, err := g.remove(t.Context(), "support", "tickets/9")
		require.NoError(t, err)
		assert.Equal(t, Report{}, rep)
	})
	t.Run("takes the document back, a shared atom stays", func(t *testing.T) {
		rep, err := g.remove(t.Context(), "support", "tickets/2")
		require.NoError(t, err)
		assert.Equal(t, Report{Removed: 1, AtomsGone: 1}, rep)
		err = ws.Cat.View(t.Context(), func(tx *catalog.Tx) error { _, err := tx.GetEntry(ws.RootID, "support/tickets/2.md"); return err })
		assert.ErrorIs(t, err, catalog.ErrNotFound)
		os, err := g.ListDoc(t.Context(), "support")
		require.NoError(t, err)
		assert.Equal(t, []string{"tickets/1"}, os)
	})
	t.Run("an invalid origin is an error", func(t *testing.T) {
		_, err := g.remove(t.Context(), "support", "../x")
		assert.Error(t, err)
	})
}

func TestIngester_UpdateDoc(t *testing.T) {
	ws := openWS(t)
	g := &Ingester{WS: ws}
	d := docs()
	_, err := g.CreateDoc(t.Context(), "support", d...)
	require.NoError(t, err)
	t.Run("removes the origins that are gone in the source", func(t *testing.T) {
		rep, err := g.UpdateDoc(t.Context(), "support", d[:1])
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Removed)
		assert.Equal(t, 1, rep.Unchanged)
		origins, err := g.ListDoc(t.Context(), "support")
		require.NoError(t, err)
		assert.Equal(t, []string{"tickets/1"}, origins)
		err = ws.Cat.View(t.Context(), func(tx *catalog.Tx) error { _, err := tx.GetEntry(ws.RootID, "support/tickets/2.md"); return err })
		assert.ErrorIs(t, err, catalog.ErrNotFound)
	})
	t.Run("does nothing the second time", func(t *testing.T) {
		rep, err := g.UpdateDoc(t.Context(), "support", d[:1])
		require.NoError(t, err)
		assert.Equal(t, Report{Docs: 1, Unchanged: 1}, rep)
	})
	t.Run("adds new origins", func(t *testing.T) {
		rep, err := g.UpdateDoc(t.Context(), "support", d)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Added)
		assert.Zero(t, rep.Removed)
	})
}

// hashOf is the hash ingest gives an atom of the text.
func hashOf(text string) string { return ents.HashView(ents.ViewOf(strings.TrimSpace(text))) }
