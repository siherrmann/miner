package graph

import (
	"context"
	"errors"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublisher_grammarVersion(t *testing.T) {
	t.Run("is the version without a model, whatever the publisher's model", func(t *testing.T) {
		assert.Equal(t, (&Publisher{}).version(), (&Publisher{Sig: "m"}).grammarVersion())
	})
}

func TestPublisher_stored(t *testing.T) {
	ws, eng := newWS(t)
	text := topicDoc(0, 0, 3)
	put(t, ws, "a.md", text)
	build(t, ws, eng, nil)
	p := &Publisher{WS: ws}
	t.Run("the version of the stored set", func(t *testing.T) {
		assert.Equal(t, p.version(), p.stored(ctx, ws.RootID, blob.Sum([]byte(text))))
	})
	t.Run("empty without a set", func(t *testing.T) {
		assert.Empty(t, p.stored(ctx, ws.RootID, "none"))
	})
}

func TestPublisher_compatible(t *testing.T) {
	p := &Publisher{Sig: "m"}
	t.Run("a set of this atomizer with any model", func(t *testing.T) {
		assert.True(t, p.compatible(ents.Version+"|other"))
		assert.True(t, p.compatible(ents.Version+"|none"))
	})
	t.Run("a set of another atomizer", func(t *testing.T) {
		assert.False(t, p.compatible("ents-v0|m"))
		assert.False(t, p.compatible(""))
	})
}

func TestPublisher_rederivable(t *testing.T) {
	ws, eng := newWS(t)
	text := topicDoc(0, 0, 3)
	put(t, ws, "a.md", text)
	build(t, ws, eng, nil)
	h := blob.Sum([]byte(text))
	t.Run("a set of another level of this atomizer", func(t *testing.T) {
		assert.True(t, (&Publisher{WS: ws, Sig: "m"}).rederivable(ctx, ws.RootID, h))
	})
	t.Run("a set of this very version needs nothing", func(t *testing.T) {
		assert.False(t, (&Publisher{WS: ws}).rederivable(ctx, ws.RootID, h))
	})
	t.Run("a blob without a set is parsed", func(t *testing.T) {
		assert.False(t, (&Publisher{WS: ws, Sig: "m"}).rederivable(ctx, ws.RootID, "none"))
	})
}

func TestPublisher_complete(t *testing.T) {
	t.Run("a scanned document is completed from its stored set without a parse", func(t *testing.T) {
		files := corpus(2, 3, 10)
		ref, eng := newWS(t)
		putAll(t, ref, files)
		m0 := &fakeModel{}
		build(t, ref, eng, m0)
		want := snapshot(t, ref)

		ws, _ := newWS(t)
		putAll(t, ws, files)
		var docs []Doc
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			es, err := tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
			for _, e := range es {
				docs = append(docs, Doc{Path: e.Path, Blob: e.Blob})
			}
			return err
		}))
		ex := &outliner{Engine: eng, WS: ws, Publisher: &Publisher{WS: ws}}
		st, err := ex.process(ctx, docs, false)
		require.NoError(t, err)
		require.Equal(t, len(docs), st.Docs, "the scan parsed every document")

		m := &fakeModel{}
		rep := build(t, ws, eng, m)
		assert.Equal(t, len(docs), rep.Completed, "every document was completed from its stored set")
		assert.Equal(t, 0, rep.Know.Docs, "the build parsed no document")
		got := snapshot(t, ws)
		assert.Equal(t, want.Ents, got.Ents)
		assert.Equal(t, want.Edges, got.Edges)
		assert.Equal(t, m0.texts, m.texts, "the model read the same atoms")
		for _, d := range docs {
			var a, c catalog.MentionSet
			require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error { var e error; a, e = catalog.GetMentions(tx, ws.RootID, d.Blob); return e }))
			require.NoError(t, ref.Cat.View(ctx, func(tx *catalog.Tx) error { var e error; c, e = catalog.GetMentions(tx, ref.RootID, d.Blob); return e }))
			assert.Equal(t, c.Mentions, a.Mentions)
			assert.Equal(t, c.Atoms, a.Atoms)
			assert.Equal(t, c.Edges, a.Edges)
		}
		rep = build(t, ws, eng, &fakeModel{})
		assert.Equal(t, 0, rep.Completed, "a second build has nothing to do")
		assert.Equal(t, 0, rep.Derived)
	})

	ws, eng := newWS(t)
	text := topicDoc(0, 0, 3)
	put(t, ws, "a.md", text)
	build(t, ws, eng, nil)
	doc := Doc{Path: "a.md", Blob: blob.Sum([]byte(text))}
	p := &Publisher{WS: ws, Sig: "m"}
	read := func(b []byte) func(context.Context, Doc) ([]byte, error) {
		return func(context.Context, Doc) ([]byte, error) { return b, nil }
	}

	t.Run("a document without a stored set is an error", func(t *testing.T) {
		err := p.complete(ctx, ws.RootID, []Doc{{Path: "b.md", Blob: "none"}}, read([]byte(text)))
		assert.ErrorIs(t, err, catalog.ErrNotFound)
	})
	t.Run("a read error is returned", func(t *testing.T) {
		boom := errors.New("boom")
		err := p.complete(ctx, ws.RootID, []Doc{doc}, func(context.Context, Doc) ([]byte, error) { return nil, boom })
		assert.ErrorIs(t, err, boom)
	})
	t.Run("bytes shorter than an atom are refused", func(t *testing.T) {
		err := p.complete(ctx, ws.RootID, []Doc{doc}, read([]byte(text[:10])))
		assert.ErrorContains(t, err, "outside the blob")
	})
	t.Run("bytes that do not hash to the stored atoms are refused", func(t *testing.T) {
		b := []byte(text)
		for i := len(b) - 40; i < len(b); i++ {
			if b[i] >= 'a' && b[i] <= 'z' {
				b[i] = 'q'
			}
		}
		err := p.complete(ctx, ws.RootID, []Doc{doc}, read(b))
		assert.ErrorContains(t, err, "does not hash to its stored hash")
	})
	t.Run("the set gets the publisher's version", func(t *testing.T) {
		require.NoError(t, p.complete(ctx, ws.RootID, []Doc{doc}, read([]byte(text))))
		assert.Equal(t, p.version()+openSuffix, p.stored(ctx, ws.RootID, doc.Blob), "no entities handed in: the set is open")
	})
}
