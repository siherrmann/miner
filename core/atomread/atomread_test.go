package atomread

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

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

// putDoc stores a document and, when ms is not nil, its mention set (as the graph build would).
func putDoc(t testing.TB, ws *knowledge.Workspace, p, text string, ms *catalog.MentionSet) string {
	t.Helper()
	ctx := context.Background()
	r, err := ws.Put(ctx, p, []byte(text), "1")
	require.NoError(t, err)
	if ms != nil {
		ms.Blob, ms.Version, ms.Path = r.Blob, "t", p
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMentions(tx, ws.RootID, *ms) }))
	}
	return r.Blob
}

func TestDocs(t *testing.T) {
	ctx := context.Background()
	ws := openWS(t)
	require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	a := putDoc(t, ws, "docs/a.md", "alpha. beta.", &catalog.MentionSet{Atoms: []catalog.AtomRef{
		{Start: 0, End: 6, Hash: "ha"},
		{Start: 7, End: 12, Hash: "hb"},
		{Start: 3, End: 3, Hash: "empty"},
		{Start: 1, End: 4},
		{Start: -1, End: 4, Hash: "negative"},
	}})
	putDoc(t, ws, "docs/b.md", "alpha. beta.", nil) // same blob as a.md, under a second path
	putDoc(t, ws, "docs/code.go", "package x\n// c\nfunc F() {}\n", &catalog.MentionSet{
		Atoms:  []catalog.AtomRef{{Start: 10, End: 14, Hash: "comment"}},
		Chunks: []catalog.AtomRef{{Start: 15, End: 26, Hash: "decl"}},
	})
	putDoc(t, ws, "docs/unread.md", "not derived yet", nil)
	putDoc(t, ws, "other/c.md", "delta.", &catalog.MentionSet{Atoms: []catalog.AtomRef{{Start: 0, End: 6, Hash: "hd"}}})

	t.Run("returns the documents of the pipelines in path order with their atoms", func(t *testing.T) {
		docs, unread, err := Docs(ctx, ws, nil)
		require.NoError(t, err)
		var paths []string
		for _, d := range docs {
			paths = append(paths, d.Path)
		}
		assert.Equal(t, []string{"docs/a.md", "docs/b.md", "docs/code.go"}, paths, "other/ is in no pipeline")
		assert.Equal(t, a, docs[0].Blob)
		assert.Equal(t, []Atom{{Hash: "ha", Start: 0, End: 6}, {Hash: "hb", Start: 7, End: 12}}, docs[0].Atoms, "empty, hashless and negative spans are dropped")
		assert.Equal(t, docs[0].Atoms, docs[1].Atoms, "a blob under two paths is returned once per path")
		assert.Equal(t, 1, unread)
	})
	t.Run("the chunks are the atoms when there are any", func(t *testing.T) {
		docs, _, err := Docs(ctx, ws, nil)
		require.NoError(t, err)
		assert.Equal(t, []Atom{{Hash: "decl", Start: 15, End: 26}}, docs[2].Atoms)
	})
	t.Run("accept filters the entries", func(t *testing.T) {
		docs, unread, err := Docs(ctx, ws, func(e catalog.Entry) bool { return e.Path == "docs/code.go" })
		require.NoError(t, err)
		require.Len(t, docs, 1)
		assert.Equal(t, "docs/code.go", docs[0].Path)
		assert.Equal(t, 0, unread, "a refused file is not counted as unread")
	})
}

func TestReader_Forget(t *testing.T) {
	ctx := context.Background()
	ws := openWS(t)
	b := putDoc(t, ws, "docs/a.md", "alpha.", nil)

	t.Run("drops the cached blob so the next read fetches it again", func(t *testing.T) {
		r := &Reader{WS: ws}
		_, err := r.Bytes(ctx, "", Doc{Path: "docs/a.md", Blob: b})
		require.NoError(t, err)
		require.Contains(t, r.blobs, b)
		r.Forget(b)
		assert.NotContains(t, r.blobs, b)
	})
	t.Run("forgetting on an empty reader does nothing", func(t *testing.T) {
		assert.NotPanics(t, func() { (&Reader{WS: ws}).Forget(b) })
	})
}

func TestReader_Bytes(t *testing.T) {
	ctx := t.Context()
	st := newStore(t)
	ws := openOn(t, st)
	stored, err := ws.Put(ctx, "docs/a.md", []byte("stored text"), "")
	require.NoError(t, err)
	require.NoError(t, st.Write(ctx, "src/main.go", []byte("package main")))
	tree := Doc{Path: "main.go", Blob: blob.Sum([]byte("package main")), Tree: true}

	t.Run("a stored document is read from the blob store", func(t *testing.T) {
		b, err := (&Reader{WS: ws}).Bytes(ctx, "", Doc{Path: "docs/a.md", Blob: stored.Blob})
		require.NoError(t, err)
		assert.Equal(t, "stored text", string(b))
	})
	t.Run("a working tree document is read from the project folder", func(t *testing.T) {
		b, err := (&Reader{WS: ws}).Bytes(ctx, "src", tree)
		require.NoError(t, err)
		assert.Equal(t, "package main", string(b))
	})
	t.Run("a working tree document is verified against its hash", func(t *testing.T) {
		d := tree
		d.Blob = blob.Sum([]byte("something else"))
		_, err := (&Reader{WS: ws}).Bytes(ctx, "src", d)
		assert.ErrorIs(t, err, knowledge.ErrChanged)
	})
	t.Run("a missing file is an error", func(t *testing.T) {
		d := tree
		d.Path = "gone.go"
		_, err := (&Reader{WS: ws}).Bytes(ctx, "src", d)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestHeadingAt(t *testing.T) {
	text := "# Titel\n\nerster Absatz\n\n## Abschnitt Zwei\n\nzweiter Absatz\n"
	cases := []struct {
		name, text, want string
		pos              int
	}{
		{"nothing above the start", text, "", 0},
		{"the title above the first paragraph", text, "Titel", len("# Titel\n\nerster")},
		{"the nearest heading wins", text, "Abschnitt Zwei", len(text) - 3},
		{"source code has none", "no heading here", "", 5},
		{"a hash tag is no heading", "#tag is no heading\n", "", 10},
		{"seven marks are no heading", "####### deep\ntext", "", 15},
		{"a position past the end reads to the end", "# End\nx", "End", 99},
		{"a negative position has nothing above it", "# A\nx", "", -5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, HeadingAt(c.text, c.pos))
		})
	}
}

func FuzzHeadingAt(f *testing.F) {
	f.Add("# Titel\n\nerster Absatz\n\n## Abschnitt Zwei\n", 20)
	f.Add("#tag is no heading\n", 10)
	f.Add("# A\nx", -5)
	f.Fuzz(func(t *testing.T, text string, pos int) {
		h := HeadingAt(text, pos)
		assert.LessOrEqual(t, len(h), len(text))
		assert.NotContains(t, h, "\n")
	})
}
