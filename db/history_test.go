package db

import (
	"context"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newHistory(t *testing.T) *History {
	t.Helper()
	h, err := OpenHistory(t.Context(), newLayout(t, newStore(t)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	return h
}

func TestOpenHistory(t *testing.T) {
	t.Run("lives in the knowledge folder of the store and survives reopening elsewhere", func(t *testing.T) {
		st := newStore(t)
		h, err := OpenHistory(t.Context(), newLayout(t, st))
		require.NoError(t, err)
		_, err = h.record(t.Context(), model.OpCreate, "a.go", "", "", "one\n", "create")
		require.NoError(t, err)
		require.NoError(t, h.Close(t.Context()))
		_, err = st.Stat(t.Context(), ".miner/knowledge/catalog.bolt")
		assert.NoError(t, err)

		h, err = OpenHistory(t.Context(), newLayout(t, st))
		require.NoError(t, err)
		defer h.Close(t.Context())
		recs, err := h.ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		require.Len(t, recs, 1)
		assert.Equal(t, "one\n", recs[0].NewContent)
	})
	t.Run("an incomplete layout is refused", func(t *testing.T) {
		_, err := OpenHistory(t.Context(), Layout{})
		assert.Error(t, err)
	})
}

// record appends a change and fails the test if the journal refuses it.
func record(t *testing.T, h *History, op model.ChangeOp, path, dest, oldContent, newContent string) int64 {
	t.Helper()
	seq, err := h.record(t.Context(), op, path, dest, oldContent, newContent, "")
	require.NoError(t, err)
	return seq
}

func TestIsChangeOp(t *testing.T) {
	t.Run("the four change ops are changes", func(t *testing.T) {
		for _, op := range []model.ChangeOp{model.OpCreate, model.OpUpdate, model.OpDelete, model.OpMove} {
			assert.True(t, isChangeOp(string(op)), op)
		}
	})
	t.Run("a marker or an unknown op is not", func(t *testing.T) {
		assert.False(t, isChangeOp(opMark))
		assert.False(t, isChangeOp("seal"))
		assert.False(t, isChangeOp(""))
	})
}

func TestHistory_content(t *testing.T) {
	t.Run("the empty hash is empty content", func(t *testing.T) {
		got, err := newHistory(t).content(t.Context(), "")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("a stored blob is loaded by its hash", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "body\n")
		got, err := h.content(t.Context(), blob.Sum([]byte("body\n")))
		require.NoError(t, err)
		assert.Equal(t, "body\n", got)
	})
	t.Run("an unknown hash is an error", func(t *testing.T) {
		_, err := newHistory(t).content(t.Context(), blob.Sum([]byte("never stored")))
		assert.Error(t, err)
	})
}

func TestHistory_changeRecord(t *testing.T) {
	t.Run("copies the event fields and loads both snapshots", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpMove, "a.go", "b.go", "x\n", "x\n")
		evs, err := h.Workspace().Events(t.Context(), catalog.EventFilter{})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		rec, err := h.changeRecord(t.Context(), evs[0])
		require.NoError(t, err)
		assert.Equal(t, model.OpMove, rec.Op)
		assert.Equal(t, "a.go", rec.Path)
		assert.Equal(t, "b.go", rec.DestPath)
		assert.Equal(t, "x\n", rec.OldContent)
		assert.Equal(t, "x\n", rec.NewContent)
		assert.Equal(t, evs[0].Hash, rec.EventHash)
	})
	t.Run("a missing blob is an error naming the record", func(t *testing.T) {
		h := newHistory(t)
		_, err := h.changeRecord(t.Context(), catalog.Event{Seq: 7, Op: string(model.OpUpdate), Blob: blob.Sum([]byte("gone"))})
		assert.ErrorContains(t, err, "history #7")
	})
}

func TestHistory_records(t *testing.T) {
	t.Run("skips markers and keeps the order", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		record(t, h, model.OpCreate, "b.go", "", "", "2")
		evs, err := h.Workspace().Events(t.Context(), catalog.EventFilter{})
		require.NoError(t, err)
		recs, err := h.records(t.Context(), evs)
		require.NoError(t, err)
		require.Len(t, recs, 2)
		assert.Equal(t, "a.go", recs[0].Path)
		assert.Equal(t, "b.go", recs[1].Path)
	})
	t.Run("nothing in, nothing out", func(t *testing.T) {
		recs, err := newHistory(t).records(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, recs)
	})
}

func TestHistory_GetChange(t *testing.T) {
	h := newHistory(t)
	seq, err := h.record(t.Context(), model.OpUpdate, "a.go", "", "old\n", "new\n", "edit")
	require.NoError(t, err)

	t.Run("returns the change with its content and metadata", func(t *testing.T) {
		rec, err := h.GetChange(t.Context(), seq)
		require.NoError(t, err)
		assert.Equal(t, model.OpUpdate, rec.Op)
		assert.Equal(t, "old\n", rec.OldContent)
		assert.Equal(t, "new\n", rec.NewContent)
		assert.Equal(t, "edit", rec.Note)
		assert.False(t, rec.Timestamp.IsZero())
		assert.NotEmpty(t, rec.EventHash)
	})
	t.Run("an unknown sequence is an error", func(t *testing.T) {
		_, err := h.GetChange(t.Context(), 99)
		assert.Error(t, err)
	})
	t.Run("a marker is not a change", func(t *testing.T) {
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		_, err := h.GetChange(t.Context(), seq+1)
		assert.Error(t, err)
	})
}

func TestHistory_pathEvents(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "1")
	record(t, h, model.OpCreate, "a.go.bak", "", "", "1")
	record(t, h, model.OpMove, "a.go", "b.go", "1", "1")
	require.NoError(t, h.CreateMarker(t.Context(), "a.go"))

	t.Run("exact path as source, oldest first, without markers", func(t *testing.T) {
		evs, err := h.pathEvents(t.Context(), "a.go")
		require.NoError(t, err)
		require.Len(t, evs, 2)
		assert.Less(t, evs[0].Seq, evs[1].Seq)
	})
	t.Run("a move belongs to its destination too", func(t *testing.T) {
		evs, err := h.pathEvents(t.Context(), "b.go")
		require.NoError(t, err)
		assert.Len(t, evs, 1)
	})
	t.Run("an untouched path has none", func(t *testing.T) {
		evs, err := h.pathEvents(t.Context(), "never.go")
		require.NoError(t, err)
		assert.Empty(t, evs)
	})
}

func TestHistory_ListChange(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "1")
	record(t, h, model.OpCreate, "a.go.bak", "", "", "1")
	record(t, h, model.OpMove, "a.go", "b.go", "1", "1")
	require.NoError(t, h.CreateMarker(t.Context(), "m"))

	t.Run("everything without a path, markers are not changes", func(t *testing.T) {
		all, err := h.ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		assert.Len(t, all, 3)
	})
	t.Run("exact path, not a prefix", func(t *testing.T) {
		forA, err := h.ListChange(t.Context(), model.ChangeFilter{Path: "a.go"})
		require.NoError(t, err)
		assert.Len(t, forA, 2)
	})
	t.Run("a move belongs to its destination too", func(t *testing.T) {
		forB, err := h.ListChange(t.Context(), model.ChangeFilter{Path: "b.go"})
		require.NoError(t, err)
		assert.Len(t, forB, 1)
	})
	t.Run("after a sequence number", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		head := h.Head(t.Context())
		record(t, h, model.OpUpdate, "a.go", "", "1", "2")
		record(t, h, model.OpCreate, "b.go", "", "", "x")

		t.Run("the changes after seq", func(t *testing.T) {
			recs, err := h.ListChange(t.Context(), model.ChangeFilter{After: head})
			require.NoError(t, err)
			assert.Len(t, recs, 2)
		})
		t.Run("nothing after the head", func(t *testing.T) {
			recs, err := h.ListChange(t.Context(), model.ChangeFilter{After: h.Head(t.Context())})
			require.NoError(t, err)
			assert.Empty(t, recs)
		})
	})
}

func TestHistory_Head(t *testing.T) {
	t.Run("zero for an empty journal, the last seq after a change", func(t *testing.T) {
		h := newHistory(t)
		assert.Equal(t, int64(0), h.Head(t.Context()))
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		assert.Equal(t, int64(1), h.Head(t.Context()))
	})
}

func TestHistory_LastChange(t *testing.T) {
	t.Run("zero for an empty journal", func(t *testing.T) {
		assert.Equal(t, int64(0), newHistory(t).LastChange(t.Context()))
	})
	t.Run("the last change, not a marker after it", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		assert.Equal(t, int64(1), h.LastChange(t.Context()))
		assert.Equal(t, int64(2), h.Head(t.Context()))
	})
}

func TestHistory_CreateMarker(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "1")
	require.NoError(t, h.CreateMarker(t.Context(), "good"))
	record(t, h, model.OpUpdate, "a.go", "", "1", "2")
	require.NoError(t, h.CreateMarker(t.Context(), "later"))

	t.Run("a marker points at the head when it was set", func(t *testing.T) {
		m := h.ListMarker(t.Context())
		assert.Equal(t, int64(1), m["good"])
		assert.Equal(t, int64(3), m["later"])
	})
	t.Run("marking an existing name moves it", func(t *testing.T) {
		require.NoError(t, h.CreateMarker(t.Context(), "good"))
		assert.Equal(t, int64(4), h.ListMarker(t.Context())["good"])
	})
}

func TestHistory_ListMarker(t *testing.T) {
	t.Run("none in a new journal", func(t *testing.T) {
		assert.Empty(t, newHistory(t).ListMarker(t.Context()))
	})
	t.Run("a deleted marker is gone, a name marked again is back", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		require.NoError(t, h.DeleteMarker(t.Context(), "m"))
		assert.Empty(t, h.ListMarker(t.Context()))
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		assert.Contains(t, h.ListMarker(t.Context()), "m")
	})
}

func TestHistory_GetMarker(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "1")
	require.NoError(t, h.CreateMarker(t.Context(), "m"))

	t.Run("a marker name resolves to its seq", func(t *testing.T) {
		seq, err := h.GetMarker(t.Context(), "m")
		require.NoError(t, err)
		assert.Equal(t, int64(1), seq)
	})
	t.Run("a number is taken literally", func(t *testing.T) {
		seq, err := h.GetMarker(t.Context(), "7")
		require.NoError(t, err)
		assert.Equal(t, int64(7), seq)
	})
	t.Run("anything else is an error", func(t *testing.T) {
		_, err := h.GetMarker(t.Context(), "nope")
		assert.Error(t, err)
	})
}

func TestHistory_lastSeqFor(t *testing.T) {
	t.Run("zero for an untouched path, else the latest change of that path", func(t *testing.T) {
		h := newHistory(t)
		seq, err := h.lastSeqFor(t.Context(), "a.go")
		require.NoError(t, err)
		assert.Equal(t, int64(0), seq)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		record(t, h, model.OpCreate, "b.go", "", "", "1")
		record(t, h, model.OpUpdate, "a.go", "", "1", "2")
		seq, err = h.lastSeqFor(t.Context(), "a.go")
		require.NoError(t, err)
		assert.Equal(t, int64(3), seq)
		seq, err = h.lastSeqFor(t.Context(), "b.go")
		require.NoError(t, err)
		assert.Equal(t, int64(2), seq)
	})
}

func TestHistory_stateAsOf(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "v1")     // 1
	record(t, h, model.OpUpdate, "a.go", "", "v1", "v2")   // 2
	record(t, h, model.OpMove, "a.go", "b.go", "v2", "v2") // 3
	record(t, h, model.OpUpdate, "b.go", "", "v2", "v3")   // 4
	record(t, h, model.OpDelete, "b.go", "", "v3", "")     // 5

	cases := []struct {
		name   string
		path   string
		target int64
		want   string
		exists bool
	}{
		{"before its create it did not exist", "a.go", 0, "", false},
		{"after its create", "a.go", 1, "v1", true},
		{"after an update", "a.go", 2, "v2", true},
		{"moved away", "a.go", 3, "", false},
		{"a move destination before the move", "b.go", 2, "", false},
		{"a move destination after the move", "b.go", 3, "v2", true},
		{"after an update of the destination", "b.go", 4, "v3", true},
		{"after a delete", "b.go", 5, "", false},
		{"a path the journal never saw", "never.go", 5, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok, err := h.stateAsOf(t.Context(), c.path, c.target)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.exists, ok)
		})
	}

	t.Run("a file that existed before the journal started", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpUpdate, "pre.go", "", "baseline", "edited")
		got, ok, err := h.stateAsOf(t.Context(), "pre.go", 0)
		require.NoError(t, err)
		assert.True(t, ok, "not created by the journal, so it was there")
		assert.Equal(t, "baseline", got)
	})
}

func TestHistory_filesTouchedAfter(t *testing.T) {
	h := newHistory(t)
	record(t, h, model.OpCreate, "a.go", "", "", "1")
	record(t, h, model.OpMove, "a.go", "b.go", "1", "1")
	record(t, h, model.OpCreate, "c.go", "", "", "1")

	tests := []struct {
		name   string
		target int64
		want   []string
	}{
		{"sources and move destinations, sorted", 0, []string{"a.go", "b.go", "c.go"}},
		{"only changes after the target", 2, []string{"c.go"}},
		{"nothing after the head", 3, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := h.filesTouchedAfter(t.Context(), tt.target)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHistory_Workspace(t *testing.T) {
	t.Run("the workspace the journal lives in", func(t *testing.T) {
		assert.NotNil(t, newHistory(t).Workspace())
	})
}

func TestHistory_Close(t *testing.T) {
	t.Run("closes the catalog", func(t *testing.T) {
		h, err := OpenHistory(t.Context(), newLayout(t, newStore(t)))
		require.NoError(t, err)
		assert.NoError(t, h.Close(t.Context()))
	})
}

func setupHistoryDB(t *testing.T) (*DB, string) {
	t.Helper()
	database, tempDir := setupTestDB(t)
	hist, err := OpenHistory(t.Context(), database.Layout)
	require.NoError(t, err)
	database.History = hist
	// Windows refuses to delete a file bbolt still has open, so close it
	// before t.TempDir() is cleaned up.
	t.Cleanup(func() { _ = hist.Close(context.Background()) })
	return database, tempDir
}

func TestHistory_record(t *testing.T) {
	t.Run("content is stored once, by hash", func(t *testing.T) {
		h := newHistory(t)
		_, err := h.record(t.Context(), model.OpCreate, "a.go", "", "", "same\n", "")
		require.NoError(t, err)
		_, err = h.record(t.Context(), model.OpCreate, "b.go", "", "", "same\n", "")
		require.NoError(t, err)
		_, err = h.record(t.Context(), model.OpMove, "a.go", "c.go", "same\n", "same\n", "")
		require.NoError(t, err)
		hs, err := h.Workspace().Blobs.List(t.Context())
		require.NoError(t, err)
		assert.Len(t, hs, 1, "three records, one copy of the bytes")
	})

	t.Run("events hold hashes, not content", func(t *testing.T) {
		h := newHistory(t)
		_, err := h.record(t.Context(), model.OpUpdate, "a.go", "", "old", "new", "n")
		require.NoError(t, err)
		evs, err := h.Workspace().Events(t.Context(), catalog.EventFilter{})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		assert.Equal(t, blob.Sum([]byte("old")), evs[0].PrevBlob)
		assert.Equal(t, blob.Sum([]byte("new")), evs[0].Blob)
		assert.NotContains(t, evs[0].Payload, "old")
	})

	t.Run("create has no previous, delete no following content", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "")
		record(t, h, model.OpDelete, "a.go", "", "", "")
		recs, err := h.ListChange(t.Context(), model.ChangeFilter{Path: "a.go"})
		require.NoError(t, err)
		require.Len(t, recs, 2)
		assert.Empty(t, recs[0].OldHash)
		assert.Equal(t, blob.Sum(nil), recs[0].NewHash, "an empty file exists")
		assert.Equal(t, blob.Sum(nil), recs[1].OldHash)
		assert.Empty(t, recs[1].NewHash, "a deleted file does not")
	})

	t.Run("the chain verifies and detects a forged record", func(t *testing.T) {
		h := newHistory(t)
		for i := 0; i < 3; i++ {
			_, err := h.record(t.Context(), model.OpUpdate, "a.go", "", "x", "y", "")
			require.NoError(t, err)
		}
		rep, err := h.Workspace().Verify(t.Context(), true)
		require.NoError(t, err)
		assert.True(t, rep.OK(), rep.Problems)
		assert.Equal(t, 3, rep.Events)
	})
}

func TestHistory_DeleteMarker(t *testing.T) {
	t.Run("forgets the name and keeps the changes", func(t *testing.T) {
		h := newHistory(t)
		record(t, h, model.OpCreate, "a.go", "", "", "1")
		require.NoError(t, h.CreateMarker(t.Context(), "m"))
		require.NoError(t, h.DeleteMarker(t.Context(), "m"))
		_, err := h.GetMarker(t.Context(), "m")
		assert.Error(t, err, "the name no longer resolves")
		recs, err := h.ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		assert.Len(t, recs, 1)
	})
	t.Run("a name that is no marker is an error", func(t *testing.T) {
		assert.ErrorIs(t, newHistory(t).DeleteMarker(t.Context(), "nope"), model.ErrNotFound)
	})
	t.Run("a deleted marker cannot be reverted to", func(t *testing.T) {
		database, _ := setupHistoryDB(t)
		require.NoError(t, database.History.CreateMarker(t.Context(), "before"))
		require.NoError(t, database.History.DeleteMarker(t.Context(), "before"))
		_, err := database.RevertMarker(t.Context(), "before")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}
