package knowledge

import (
	"context"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyReport_OK(t *testing.T) {
	t.Run("no problems", func(t *testing.T) {
		assert.True(t, VerifyReport{Events: 3}.OK())
	})
	t.Run("a problem", func(t *testing.T) {
		assert.False(t, VerifyReport{Problems: []string{"x"}}.OK())
	})
}

func TestWorkspace_Verify(t *testing.T) {
	ctx := context.Background()
	t.Run("missing and corrupt blobs are found with deep", func(t *testing.T) {
		ws := newWS(t)
		r, err := ws.Put(ctx, "a", []byte("data"), "")
		require.NoError(t, err)
		rep, err := ws.Verify(ctx, true)
		require.NoError(t, err)
		require.True(t, rep.OK())
		assert.NotEmpty(t, rep.HeadHash)
		assert.Equal(t, int64(1), rep.HeadSeq)
		assert.Equal(t, 1, rep.BlobsChecked)
		require.NoError(t, ws.Project.Write(ctx, knowledge+"/blobs/"+r.Blob[:2]+"/"+r.Blob, []byte("evil")))
		rep, err = ws.Verify(ctx, true)
		require.NoError(t, err)
		assert.False(t, rep.OK())
		rep, err = ws.Verify(ctx, false)
		require.NoError(t, err)
		assert.True(t, rep.OK(), "without --deep bytes are not re-read")
	})
	t.Run("a changed catalog row under a seal is found", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "law")
		require.NoError(t, err)
		// tamper with the entry directly, bypassing every check
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "law/a.md")
			require.NoError(t, err)
			e.Blob = blob.Sum([]byte("forged"))
			return tx.UpdateEntry(e)
		}))
		rep, err := ws.Verify(ctx, false)
		require.NoError(t, err)
		require.False(t, rep.OK())
		assert.Contains(t, rep.Problems[0], "merkle root changed")
	})
	t.Run("files kept in the working tree are not read from the blob store", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.InsertEntry(catalog.Entry{Root: ws.RootID, Path: "t.go", Kind: catalog.KindFile, Blob: blob.Sum([]byte("absent")), Attrs: map[string]string{"store": "tree"}})
		}))
		_, err := ws.Append(ctx, catalog.Event{Op: "add", Path: "t.go", Blob: blob.Sum([]byte("absent")), Payload: "store=tree"})
		require.NoError(t, err)
		rep, err := ws.Verify(ctx, true)
		require.NoError(t, err)
		assert.True(t, rep.OK(), rep.Problems)
		assert.Zero(t, rep.BlobsChecked)
	})
	t.Run("a blob only the journal names is checked", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Append(ctx, catalog.Event{Op: "add", Path: "gone", Blob: blob.Sum([]byte("never stored"))})
		require.NoError(t, err)
		rep, err := ws.Verify(ctx, true)
		require.NoError(t, err)
		require.False(t, rep.OK())
		assert.Contains(t, rep.Problems[0], "event #1")
	})
}
