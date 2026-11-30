package knowledge

import (
	"context"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspace_Append(t *testing.T) {
	ctx := context.Background()
	t.Run("sets the root and the workspace actor", func(t *testing.T) {
		ws := newWS(t)
		ev, err := ws.Append(ctx, catalog.Event{Root: "elsewhere", Op: "note", Path: "a"})
		require.NoError(t, err)
		assert.Equal(t, ws.RootID, ev.Root)
		assert.Equal(t, "tester", ev.Actor)
		assert.NotZero(t, ev.Seq)
		assert.NotEmpty(t, ev.Hash)
	})
	t.Run("keeps an actor the event names", func(t *testing.T) {
		ws := newWS(t)
		ev, err := ws.Append(ctx, catalog.Event{Op: "note", Actor: "bot"})
		require.NoError(t, err)
		assert.Equal(t, "bot", ev.Actor)
	})
}

func TestWorkspace_AppendChange(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	t.Run("a create carries only the new blob", func(t *testing.T) {
		ev, err := ws.AppendChange(ctx, "create", "f", "", nil, []byte("new"), false, true, "note")
		require.NoError(t, err)
		assert.Empty(t, ev.PrevBlob)
		assert.Equal(t, blob.Sum([]byte("new")), ev.Blob)
		assert.Equal(t, "note", ev.Payload)
		got, err := ws.Blobs.Get(ctx, ev.Blob)
		require.NoError(t, err)
		assert.Equal(t, "new", string(got), "the bytes are stored")
	})
	t.Run("an empty file is not an absent file", func(t *testing.T) {
		ev, err := ws.AppendChange(ctx, "update", "f", "", []byte("new"), []byte(""), true, true, "")
		require.NoError(t, err)
		assert.Equal(t, blob.Sum(nil), ev.Blob)
		assert.Equal(t, blob.Sum([]byte("new")), ev.PrevBlob)
	})
	t.Run("a delete carries only the old blob", func(t *testing.T) {
		ev, err := ws.AppendChange(ctx, "delete", "f", "", []byte(""), nil, true, false, "")
		require.NoError(t, err)
		assert.Empty(t, ev.Blob)
		assert.Equal(t, blob.Sum(nil), ev.PrevBlob)
	})
}

func TestWorkspace_Events(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	_, err := ws.Put(ctx, "docs/a.md", []byte("a"), "")
	require.NoError(t, err)
	_, err = ws.Put(ctx, "other/b.md", []byte("b"), "")
	require.NoError(t, err)
	t.Run("lists every event in order", func(t *testing.T) {
		evs, err := ws.Events(ctx, catalog.EventFilter{})
		require.NoError(t, err)
		require.Len(t, evs, 2)
		assert.Less(t, evs[0].Seq, evs[1].Seq)
	})
	t.Run("a path prefix is the log of a folder", func(t *testing.T) {
		evs, err := ws.Events(ctx, catalog.EventFilter{PathPrefix: "docs"})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		assert.Equal(t, "docs/a.md", evs[0].Path)
	})
}
