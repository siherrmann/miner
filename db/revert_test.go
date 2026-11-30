package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_RevertChange(t *testing.T) {
	t.Run("reverts a change", func(t *testing.T) {
		st := newStore(t)
		database := historyOn(t, st)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\n\nfunc One() {}\n"}))
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\n\nfunc Two() {}\n"}))
		head := database.History.Head(t.Context())
		_, err := database.RevertChange(t.Context(), head)
		require.NoError(t, err)
		assert.Equal(t, "package a\n\nfunc One() {}\n", readStore(t, st, "a.go"))
		assert.NotNil(t, database.findNode("One"))

		_, err = database.MoveFile(t.Context(), "a.go", "b.go", model.MoveOptions{})
		require.NoError(t, err)
		_, err = database.RevertChange(t.Context(), database.History.Head(t.Context()))
		require.NoError(t, err)
		assert.True(t, missing(t, st, "b.go"))
		assert.False(t, missing(t, st, "a.go"))
	})
	t.Run("LatestOnly", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		filePath := filepath.Join(tempDir, "test.go")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\nfunc main() {}"}))

		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: filePath})
		require.NoError(t, err)
		createSeq := records[0].Seq

		require.NoError(t, database.UpdateLine(t.Context(), filePath, 2, 2, "func main() { println(2) }"))

		// Reverting the (now not-latest) create should be refused.
		_, err = database.RevertChange(t.Context(), createSeq)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not the latest change")

		records, err = database.History.ListChange(t.Context(), model.ChangeFilter{Path: filePath})
		require.NoError(t, err)
		updateSeq := records[len(records)-1].Seq

		path, err := database.RevertChange(t.Context(), updateSeq)
		require.NoError(t, err)
		assert.Equal(t, filePath, path)

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, "package main\nfunc main() {}", string(content))
	})
	t.Run("UndeletesFile", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		filePath := filepath.Join(tempDir, "test.go")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\nfunc main() {}"}))
		require.NoError(t, database.DeleteFile(t.Context(), filePath))

		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: filePath})
		require.NoError(t, err)
		deleteSeq := records[len(records)-1].Seq

		path, err := database.RevertChange(t.Context(), deleteSeq)
		require.NoError(t, err)
		assert.Equal(t, filePath, path)

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, "package main\nfunc main() {}", string(content))
		assert.NotNil(t, database.findNode("main"))
	})
}

func TestDB_RevertMarker(t *testing.T) {
	t.Run("goes back to a marker, across a reopened history", func(t *testing.T) {
		st := newStore(t)
		database := historyOn(t, st)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\n"}))
		require.NoError(t, database.History.CreateMarker(t.Context(), "good"))
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "a.go", Content: "package a // changed\n"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "b.go", Content: "package b\n"}))
		require.NoError(t, database.History.Close(t.Context()))

		again := historyOn(t, st)
		reverted, err := again.RevertMarker(t.Context(), "good")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"a.go", "b.go"}, reverted)
		assert.Equal(t, "package a\n", readStore(t, st, "a.go"))
		assert.True(t, missing(t, st, "b.go"))
	})
	t.Run("a file already as it was at the marker is neither written nor recorded, a second revert changes nothing", func(t *testing.T) {
		st := newStore(t)
		database := historyOn(t, st)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\n"}))
		require.NoError(t, database.History.CreateMarker(t.Context(), "good"))
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "a.go", Content: "package a // changed\n"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "gone.go", Content: "package gone\n"}))
		require.NoError(t, database.DeleteFile(t.Context(), "gone.go"))

		reverted, err := database.RevertMarker(t.Context(), "good")
		require.NoError(t, err)
		assert.Equal(t, []string{"a.go"}, reverted)
		head := database.History.Head(t.Context())
		again, err := database.RevertMarker(t.Context(), "good")
		require.NoError(t, err)
		assert.Empty(t, again)
		assert.Equal(t, head, database.History.Head(t.Context()))
	})
	t.Run("MarkAndRevertToMarker", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		fileA := filepath.Join(tempDir, "a.go")
		fileB := filepath.Join(tempDir, "b.go")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: fileA, Content: "package main\nfunc a1() {}"}))
		require.NoError(t, database.History.CreateMarker(t.Context(), "checkpoint"))

		require.NoError(t, database.UpdateLine(t.Context(), fileA, 2, 2, "func a2() {}"))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: fileB, Content: "package main\nfunc b() {}"}))

		reverted, err := database.RevertMarker(t.Context(), "checkpoint")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{fileA, fileB}, reverted)

		contentA, err := os.ReadFile(fileA)
		require.NoError(t, err)
		assert.Equal(t, "package main\nfunc a1() {}", string(contentA))

		_, statErr := os.Stat(fileB)
		assert.True(t, os.IsNotExist(statErr), "b.go didn't exist at the marker, so it should be removed")

		assert.NotNil(t, database.findNode("a1"))
		assert.Nil(t, database.findNode("a2"))
		assert.Nil(t, database.findNode("b"))
	})
	// TestHistory_RevertToMarker_PreexistingFile covers the case that matters
	// most in practice: a file that already existed on disk (e.g. from `miner
	// index` on a pre-existing codebase) before history ever recorded anything
	// about it. Its first tracked record is an update, not a create -- reverting
	// to a marker set before that update must restore the original content, not
	// delete the file (there is no earlier model.OpCreate to say it "didn't exist").
	t.Run("PreexistingFile", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		filePath := filepath.Join(tempDir, "preexisting.go")
		original := "package main\nfunc preexisting() {}"
		require.NoError(t, os.WriteFile(filePath, []byte(original), 0644))
		require.NoError(t, database.parseFile(t.Context(), filePath))

		require.NoError(t, database.History.CreateMarker(t.Context(), "before-any-tracked-change"))
		require.NoError(t, database.UpdateLine(t.Context(), filePath, 2, 2, "func preexisting() { println(1) }"))

		reverted, err := database.RevertMarker(t.Context(), "before-any-tracked-change")
		require.NoError(t, err)
		assert.Equal(t, []string{filePath}, reverted)

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, original, string(content), "the file predates history and must be restored, not deleted")
	})
}
