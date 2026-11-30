package graph

import (
	"context"
	"os"
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/parser"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newX returns an outliner on an empty workspace that publishes grammar entities only.
func newX(t *testing.T) *outliner {
	t.Helper()
	ws := openOn(t, newStore(t))
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	return &outliner{Engine: eng, WS: ws, Publisher: &Publisher{WS: ws}}
}

// add stores a document and names it for Process.
func (x *outliner) add(t *testing.T, path, text string) Doc {
	t.Helper()
	r, err := x.WS.Put(ctx, path, []byte(text), "")
	require.NoError(t, err)
	return Doc{Path: path, Blob: r.Blob}
}

const statute = `---
Title: Testgesetz
jurabk: TG
---

# Testgesetz

##### § 1 Erstes

(1) Siehe § 2 Abs. 1 und § 3.
(2) Siehe § 2 Abs. 5.

##### § 2 Zweites

(1) Text mit §§ 1 bis 3 und 99.
(2) Nach § 12 des Handelsgesetzbuchs und § 7 BGB.

##### § 3 Drittes

Nichts.

##### (XXXX) §§ 4 bis 6 (weggefallen)
`

// linksOf returns the links of type typ hanging on blob.
func linksOf(t *testing.T, x *outliner, typ, blob string) []catalog.Link {
	var ls []catalog.Link
	require.NoError(t, x.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		ls, err = tx.ScanLinks(x.WS.RootID, catalog.LinkFilter{Typ: typ, SrcBlob: blob})
		return err
	}))
	return ls
}

func TestOutliner_process(t *testing.T) {
	t.Run("sections and contains of a statute written in Markdown", func(t *testing.T) {
		x := newX(t)
		d := x.add(t, "tg.md", statute)
		st, err := x.process(ctx, []Doc{d}, false)
		require.NoError(t, err)
		assert.Equal(t, 1, st.Docs)
		assert.Equal(t, 5, st.Sections, "the headings are all there is: no sections for paragraph signs or (1) markers")
		assert.Equal(t, map[int]int{1: 1, 5: 4}, st.ByLevel)
		defs := linksOf(t, x, "defines", d.Blob)
		assert.Len(t, defs, st.Sections)
		cons := linksOf(t, x, "contains", d.Blob)
		assert.Len(t, cons, st.Sections, "every section is contained in a parent or in the document")
		assert.Empty(t, linksOf(t, x, "cites", d.Blob), "there is no citation resolution")
	})

	t.Run("skip when already derived, force re-derives", func(t *testing.T) {
		x := newX(t)
		d := x.add(t, "a.md", "# A\n## B\n")
		st, _ := x.process(ctx, []Doc{d}, false)
		assert.Equal(t, 1, st.Docs)
		st, _ = x.process(ctx, []Doc{d}, false)
		assert.Equal(t, 0, st.Docs)
		assert.Equal(t, 1, st.Skipped)
		st, _ = x.process(ctx, []Doc{d}, true)
		assert.Equal(t, 1, st.Docs)
	})

	t.Run("a text file without an outline grammar is free text", func(t *testing.T) {
		x := newX(t)
		d := x.add(t, "config.yaml", "model: gemma\nembed: embeddinggemma\n")
		st, err := x.process(ctx, []Doc{d}, false)
		require.NoError(t, err)
		assert.Equal(t, 1, st.Docs)
	})

	t.Run("a binary without an outline grammar has no atoms", func(t *testing.T) {
		x := newX(t)
		d := x.add(t, "logo.gif", "GIF89a\x00\x01\x00\x02")
		st, err := x.process(ctx, []Doc{d}, false)
		require.NoError(t, err)
		assert.Equal(t, 0, st.Docs)
	})

	t.Run("a new version retracts the old structure", func(t *testing.T) {
		x := newX(t)
		d1 := x.add(t, "a.md", "# One\n")
		_, err := x.process(ctx, []Doc{d1}, false)
		require.NoError(t, err)
		d2 := x.add(t, "a.md", "# One\n## Two\n")
		assert.Empty(t, linksOf(t, x, "defines", d1.Blob), "the update retracted what hung on the old hash")
		st, err := x.process(ctx, []Doc{d2}, false)
		require.NoError(t, err)
		assert.Equal(t, 2, st.Sections)
	})

	t.Run("the publisher receives the entities of the parsed documents", func(t *testing.T) {
		x := newX(t)
		d := x.add(t, "a.md", "# One\n\ntext\n")
		_, err := x.process(ctx, []Doc{d}, false)
		require.NoError(t, err)
		assert.Equal(t, 1, x.Publisher.Stats.Docs)
		assert.True(t, x.Publisher.Has(ctx, x.WS.RootID, d.Blob), "the mention set of the document is stored")
	})

	t.Run("an unreadable document is an error", func(t *testing.T) {
		x := newX(t)
		x.Read = func(context.Context, Doc) ([]byte, error) { return nil, os.ErrNotExist }
		_, err := x.process(ctx, []Doc{{Path: "a.md", Blob: "b"}}, false)
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestNewStats(t *testing.T) {
	t.Run("is empty with a map to count levels into", func(t *testing.T) {
		st := newStats()
		require.NotNil(t, st.ByLevel)
		st.ByLevel[3]++
		assert.Equal(t, OutlineStats{ByLevel: map[int]int{3: 1}}, st)
	})
}

func TestSecID(t *testing.T) {
	t.Run("numbers the sections of a document", func(t *testing.T) {
		assert.Equal(t, "s0", secID(0))
		assert.Equal(t, "s12", secID(12))
	})
}
