package knowledge

import (
	"context"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linkCount counts the links of type typ in the workspace.
func linkCount(t *testing.T, ws *Workspace, typ string) int {
	t.Helper()
	n := 0
	require.NoError(t, ws.Cat.View(context.Background(), func(tx *catalog.Tx) error {
		ls, err := tx.ScanLinks(ws.RootID, catalog.LinkFilter{Typ: typ})
		n = len(ls)
		return err
	}))
	return n
}

// blobRefs is the reference count of the blob row hash.
func blobRefs(t *testing.T, ws *Workspace, hash string) int {
	t.Helper()
	refs := 0
	require.NoError(t, ws.Cat.View(context.Background(), func(tx *catalog.Tx) error {
		b, err := tx.GetBlob(ws.RootID, hash)
		refs = b.Refs
		return err
	}))
	return refs
}

func TestCleanBelowRoot(t *testing.T) {
	t.Run("a path below the root is cleaned", func(t *testing.T) {
		got, err := cleanBelowRoot("./a//b", "op")
		require.NoError(t, err)
		assert.Equal(t, "a/b", got)
	})
	t.Run("the root is refused", func(t *testing.T) {
		for _, p := range []string{"", ".", "/", "a/.."} {
			_, err := cleanBelowRoot(p, "op")
			assert.ErrorIs(t, err, errInvalid, p)
		}
	})
	t.Run("an invalid path is refused", func(t *testing.T) {
		_, err := cleanBelowRoot("a\x00", "op")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestAdjustRefs(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	run := func(hash string, delta int) int {
		var refs int
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			var err error
			refs, err = adjustRefs(tx, ws.RootID, hash, 3, delta)
			return err
		}))
		return refs
	}
	t.Run("creates the row on first use", func(t *testing.T) {
		assert.Equal(t, 1, run("h1", 1))
		assert.Equal(t, 1, blobRefs(t, ws, "h1"))
	})
	t.Run("adds and removes", func(t *testing.T) {
		assert.Equal(t, 2, run("h1", 1))
		assert.Equal(t, 1, run("h1", -1))
	})
	t.Run("never goes below zero", func(t *testing.T) {
		assert.Equal(t, 0, run("h2", -5))
		assert.Equal(t, 0, blobRefs(t, ws, "h2"))
	})
}

func TestWorkspace_Put(t *testing.T) {
	ctx := context.Background()
	t.Run("add, noop, update keeps the old version", func(t *testing.T) {
		ws := newWS(t)
		r1, err := ws.Put(ctx, "docs/a.md", []byte("v1"), "1")
		require.NoError(t, err)
		assert.Equal(t, "add", r1.Op)
		r2, err := ws.Put(ctx, "docs/a.md", []byte("v1"), "2")
		require.NoError(t, err)
		assert.Equal(t, "noop", r2.Op)
		r3, err := ws.Put(ctx, "docs/a.md", []byte("v2"), "3")
		require.NoError(t, err)
		assert.Equal(t, "update", r3.Op)
		assert.Equal(t, r1.Blob, r3.PrevBlob)

		got, err := ws.Blobs.Get(ctx, entry(t, ws, "docs/a.md").Blob)
		require.NoError(t, err)
		assert.Equal(t, "v2", string(got))
		old, err := ws.Blobs.Get(ctx, r1.Blob)
		require.NoError(t, err)
		assert.Equal(t, "v1", string(old), "the old version stays as a blob")

		evs, err := ws.Events(ctx, catalog.EventFilter{})
		require.NoError(t, err)
		require.Len(t, evs, 2, "noop writes no event")
		assert.Equal(t, "add", evs[0].Op)
		assert.Equal(t, "update", evs[1].Op)
		assert.Equal(t, r1.Blob, evs[1].PrevBlob)

		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			ls, err := tx.ScanLinks(ws.RootID, catalog.LinkFilter{Typ: "supersedes"})
			require.NoError(t, err)
			require.Len(t, ls, 1)
			assert.Equal(t, r1.Blob, ls[0].Dst)
			assert.Equal(t, r3.Blob, ls[0].SrcBlob)
			return nil
		}))
		assert.Equal(t, 0, blobRefs(t, ws, r1.Blob))
	})

	t.Run("a noop records a changed version", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "a.md", []byte("x"), "1")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "a.md", []byte("x"), "7")
		require.NoError(t, err)
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "a.md")
			require.NoError(t, err)
			assert.Equal(t, "7", e.Version)
			return nil
		}))
	})

	t.Run("update retracts what was derived from the old version", func(t *testing.T) {
		ws := newWS(t)
		r1, err := ws.Put(ctx, "a.md", []byte("one"), "1")
		require.NoError(t, err)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.ReplaceLinks(ws.RootID, "defines", r1.Blob, []catalog.Link{{Dst: "s0"}})
		}))
		_, err = ws.Put(ctx, "a.md", []byte("two"), "2")
		require.NoError(t, err)
		assert.Equal(t, 0, linkCount(t, ws, "defines"))
	})

	t.Run("shared bytes keep derived data until the last name goes", func(t *testing.T) {
		ws := newWS(t)
		r, err := ws.Put(ctx, "a.md", []byte("same"), "1")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "b.md", []byte("same"), "1")
		require.NoError(t, err)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.ReplaceLinks(ws.RootID, "defines", r.Blob, []catalog.Link{{Dst: "s0"}})
		}))
		_, err = ws.Delete(ctx, "a.md")
		require.NoError(t, err)
		assert.Equal(t, 1, linkCount(t, ws, "defines"))
		_, err = ws.Delete(ctx, "b.md")
		require.NoError(t, err)
		assert.Equal(t, 0, linkCount(t, ws, "defines"))
	})

	t.Run("folder as file and the root are refused", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "d/f", []byte("x"), "")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "d", []byte("x"), "")
		assert.ErrorIs(t, err, errInvalid)
		_, err = ws.Put(ctx, "", []byte("x"), "")
		assert.ErrorIs(t, err, errInvalid)
	})

	t.Run("sealed refuses write and update", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "law/a.md", []byte("x"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "law")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "law/a.md", []byte("y"), "")
		assert.ErrorIs(t, err, seal.ErrSealed)
		_, err = ws.Put(ctx, "law/new.md", []byte("y"), "")
		assert.ErrorIs(t, err, seal.ErrSealed)
		_, err = ws.Put(ctx, "other/new.md", []byte("y"), "")
		assert.NoError(t, err, "a sibling of a sealed folder stays open")
	})
}

func TestSubtree(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	for _, p := range []string{"a/1", "a/sub/2", "ab/3"} {
		_, err := ws.Put(ctx, p, []byte(p), "")
		require.NoError(t, err)
	}
	paths := func(top string) []string {
		var out []string
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, top)
			require.NoError(t, err)
			all, err := subtree(tx, ws.RootID, e)
			for _, e := range all {
				out = append(out, e.Path)
			}
			return err
		}))
		return out
	}
	t.Run("top first, then everything below, not a sibling with the same prefix", func(t *testing.T) {
		got := paths("a")
		require.NotEmpty(t, got)
		assert.Equal(t, "a", got[0])
		assert.ElementsMatch(t, []string{"a", "a/1", "a/sub", "a/sub/2"}, got)
	})
	t.Run("the root holds everything", func(t *testing.T) {
		got := paths("")
		assert.Equal(t, "", got[0])
		assert.Contains(t, got, "ab/3")
	})
}

func TestWorkspace_Delete(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	for _, p := range []string{"a/1", "a/2", "a/sub/3", "b"} {
		_, err := ws.Put(ctx, p, []byte(p), "")
		require.NoError(t, err)
	}
	t.Run("folder subtree", func(t *testing.T) {
		n, err := ws.Delete(ctx, "a")
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		err = ws.Cat.View(ctx, func(tx *catalog.Tx) error { _, err := tx.GetEntry(ws.RootID, "a/1"); return err })
		assert.ErrorIs(t, err, catalog.ErrNotFound)
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "delete"})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		assert.JSONEq(t, `{"files":3}`, evs[0].Payload)
	})
	t.Run("missing", func(t *testing.T) {
		_, err := ws.Delete(ctx, "nope")
		assert.ErrorIs(t, err, catalog.ErrNotFound)
	})
	t.Run("root", func(t *testing.T) {
		_, err := ws.Delete(ctx, "")
		assert.ErrorIs(t, err, errInvalid)
	})
	t.Run("open parent cannot delete a sealed child", func(t *testing.T) {
		_, err := ws.Put(ctx, "p/open.md", []byte("o"), "")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "p/locked/x.md", []byte("x"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "p/locked")
		require.NoError(t, err)
		_, err = ws.Delete(ctx, "p")
		require.ErrorIs(t, err, seal.ErrSealed)
		assert.Contains(t, err.Error(), "p/locked")
		_, err = ws.Delete(ctx, "p/open.md")
		assert.NoError(t, err, "the open sibling can still be deleted")
		_, err = ws.Delete(ctx, "p/locked")
		assert.ErrorIs(t, err, seal.ErrSealed)
	})
}

func TestWorkspace_ReadTree(t *testing.T) {
	st := newStore(t)
	ws := openOn(t, st, t.TempDir())
	require.NoError(t, st.Write(t.Context(), "proj/a.go", []byte("package a")))
	t.Run("reads the project file below the folder", func(t *testing.T) {
		got, err := ws.ReadTree(t.Context(), "proj", "a.go", blob.Sum([]byte("package a")))
		require.NoError(t, err)
		assert.Equal(t, "package a", string(got))
	})
	t.Run("a file that changed is refused", func(t *testing.T) {
		_, err := ws.ReadTree(t.Context(), "proj", "a.go", blob.Sum([]byte("old")))
		assert.ErrorIs(t, err, ErrChanged)
	})
	t.Run("a missing file is not found", func(t *testing.T) {
		_, err := ws.ReadTree(t.Context(), "", "a.go", blob.Sum(nil))
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}
