package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sealedProject is a project in the cwd with law/ sealed and src/ open, the
// guard attached to a DB that also records history.
func sealedProject(t *testing.T) (*DB, string) {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)
	write := func(p, c string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(c), 0o644))
	}
	write("law/a.go", "package law\n\nfunc A() {}\n")
	write("law/b.go", "package law\n\nfunc B() {}\n")
	write("src/main.go", "package src\n\nfunc Main() { }\n")
	write("src/other.go", "package src\n\nfunc Other() {}\n")

	database := cwdDB(t, "")
	require.NoError(t, database.Index(t.Context(), "."))

	h, err := OpenHistory(t.Context(), database.Layout)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	database.History = h
	ctx := context.Background()
	for _, p := range []string{"law/a.go", "law/b.go", "src/main.go", "src/other.go"} {
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		_, err = h.Workspace().Put(ctx, p, data, "")
		require.NoError(t, err)
	}
	_, err = h.Workspace().Seal(ctx, "law")
	require.NoError(t, err)
	database.Seals = knowledge.NewGuard(h.Workspace())
	return database, root
}

func TestDB_sealWrite(t *testing.T) {
	t.Run("nil guard allows everything", func(t *testing.T) {
		assert.NoError(t, (&DB{}).sealWrite(t.Context(), "x", "change"))
	})
	t.Run("every mutation path refuses sealed content and leaves file and index as they were", func(t *testing.T) {
		database, _ := sealedProject(t)
		orig := readFile(t, "law/a.go")

		refused := func(t *testing.T, err error) {
			t.Helper()
			require.Error(t, err)
			assert.ErrorIs(t, err, seal.ErrSealed)
			assert.Contains(t, err.Error(), "sealed")
			assert.Equal(t, orig, readFile(t, "law/a.go"), "the file is untouched")
		}

		t.Run("UpdateLines", func(t *testing.T) {
			refused(t, database.UpdateLine(t.Context(), "law/a.go", 3, 3, "func A() { x() }"))
		})
		t.Run("InsertAfterLine", func(t *testing.T) { refused(t, database.insertAfterLine(t.Context(), "law/a.go", 1, "// x")) })
		t.Run("InsertLines", func(t *testing.T) { refused(t, database.CreateLine(t.Context(), "law/a.go", 1, "// x")) })
		t.Run("WriteFile", func(t *testing.T) {
			refused(t, database.UpdateFile(t.Context(), &model.File{Path: "law/a.go", Content: "package law\n"}))
		})
		t.Run("UpdateFunction", func(t *testing.T) {
			_, err := database.UpdateFunction(t.Context(), "law/a.go:A", "func A() { y() }")
			refused(t, err)
		})
		t.Run("DeleteFunction", func(t *testing.T) {
			_, err := database.DeleteFunction(t.Context(), "law/a.go:A")
			refused(t, err)
		})
		t.Run("DeleteFile", func(t *testing.T) { refused(t, database.DeleteFile(t.Context(), "law/a.go")) })
		t.Run("CreateFile into a sealed folder", func(t *testing.T) {
			refused(t, database.CreateFile(t.Context(), &model.File{Path: "law/new.go", Content: "package law\n"}))
			_, err := os.Stat("law/new.go")
			assert.True(t, os.IsNotExist(err))
		})
		t.Run("CreateDirectory", func(t *testing.T) { refused(t, database.CreateFolder(t.Context(), "law/sub")) })
		t.Run("CopyFile destination", func(t *testing.T) {
			refused(t, database.CopyFile(t.Context(), "src/main.go", "law/copy.go", model.CopyOptions{}))
		})
		t.Run("CopyFile source may be read", func(t *testing.T) {
			require.NoError(t, database.CopyFile(t.Context(), "law/a.go", "src/from_law.go", model.CopyOptions{}))
		})
		t.Run("Move out of a sealed folder", func(t *testing.T) {
			_, err := database.MoveFile(t.Context(), "law/a.go", "src/moved.go", model.MoveOptions{})
			refused(t, err)
		})
		t.Run("Move into a sealed folder", func(t *testing.T) {
			_, err := database.MoveFile(t.Context(), "src/other.go", "law/other.go", model.MoveOptions{})
			require.ErrorIs(t, err, seal.ErrSealed)
			_, statErr := os.Stat("src/other.go")
			assert.NoError(t, statErr, "the source stays")
		})
		t.Run("Move a folder that contains sealed content", func(t *testing.T) {
			_, err := database.MoveFolder(t.Context(), "law", "elsewhere", model.MoveOptions{})
			refused(t, err)
		})
		t.Run("DeleteDirectory of the sealed folder", func(t *testing.T) { refused(t, database.DeleteFolder(t.Context(), "law")) })
		t.Run("MoveNode out of and into sealed", func(t *testing.T) {
			_, err := database.MoveFunction(t.Context(), "law/a.go:A", "src/main.go", 0)
			refused(t, err)
			_, err = database.MoveFunction(t.Context(), "src/main.go:Main", "law/b.go", 0)
			require.ErrorIs(t, err, seal.ErrSealed)
			assert.Contains(t, readFile(t, "src/main.go"), "func Main()", "nothing was cut out of the open file")
		})
		t.Run("Replace skips sealed files and edits the open ones", func(t *testing.T) {
			n, skipped, err := database.Replace(t.Context(), "package", "package", ReplaceOptions{All: true})
			require.NoError(t, err)
			_ = n
			assert.Contains(t, skipped, "law/a.go")
			assert.Contains(t, skipped, "law/b.go")
			assert.NotContains(t, skipped, "src/main.go")
			for _, p := range database.replaceTargets(t.Context(), "package law") {
				assert.False(t, strings.HasPrefix(p, "law/"), "no sealed target is offered: "+p)
			}
		})
		t.Run("RevertChange", func(t *testing.T) {
			_, err := database.History.record(t.Context(), model.OpUpdate, "law/a.go", "", "old", orig, "forged history entry")
			require.NoError(t, err)
			_, err = database.RevertChange(t.Context(), database.History.Head(t.Context()))
			refused(t, err)
		})
		t.Run("RevertToMarker", func(t *testing.T) {
			require.NoError(t, database.History.CreateMarker(t.Context(), "before"))
			_, err := database.History.record(t.Context(), model.OpUpdate, "law/b.go", "", "x", "y", "forged")
			require.NoError(t, err)
			_, err = database.RevertMarker(t.Context(), "before")
			require.ErrorIs(t, err, seal.ErrSealed)
		})
		t.Run("comments", func(t *testing.T) {
			_, err := database.DeleteComment(t.Context(), "law/a.go", model.CommentOptions{})
			require.NoError(t, err)
			assert.Equal(t, orig, readFile(t, "law/a.go"))
		})
	})
	t.Run("open folders stay writable and journaled", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.UpdateLine(t.Context(), "src/main.go", 3, 3, "func Main() { println() }"))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "src/new.go", Content: "package src\n"}))
		_, err := database.MoveFile(t.Context(), "src/new.go", "src/renamed.go", model.MoveOptions{})
		require.NoError(t, err)
		require.NoError(t, database.DeleteFile(t.Context(), "src/renamed.go"))
		recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: "src/main.go"})
		require.NoError(t, err)
		assert.NotEmpty(t, recs, "open edits are still journaled")
	})
}

func TestDB_sealTree(t *testing.T) {
	t.Run("nil guard allows everything", func(t *testing.T) {
		assert.NoError(t, (&DB{}).sealTree(t.Context(), "x", "delete"))
	})
	t.Run("an open folder holding a sealed one cannot be deleted", func(t *testing.T) {
		database, _ := sealedProject(t)
		// a folder that is open but contains a sealed one
		ws := database.History.Workspace()
		writeStore(t, database.Layout.Store, map[string]string{"outer/inner/c.go": "package inner\n"})
		_, err := ws.Put(t.Context(), "outer/inner/c.go", []byte("package inner\n"), "")
		require.NoError(t, err)
		_, err = ws.Seal(t.Context(), "outer/inner")
		require.NoError(t, err)
		require.ErrorIs(t, database.DeleteFolder(t.Context(), "outer"), seal.ErrSealed)
	})
}

func TestDB_sealed(t *testing.T) {
	t.Run("nil guard seals nothing", func(t *testing.T) {
		assert.False(t, (&DB{}).sealed(t.Context(), "x"))
	})

	t.Run("a path in a sealed folder is sealed, an open one is not", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.True(t, database.sealed(t.Context(), "law/a.go"))
		assert.False(t, database.sealed(t.Context(), "src/main.go"))
	})
}

func TestDB_workspaceFolder(t *testing.T) {
	t.Run("a folder the workspace holds, not a file or an unknown path", func(t *testing.T) {
		database, _ := sealedProject(t)
		for path, want := range map[string]bool{"law": true, "law/a.go": false, "nowhere": false} {
			got, err := database.workspaceFolder(t.Context(), path)
			require.NoError(t, err)
			assert.Equal(t, want, got, path)
		}
	})
	t.Run("without the workspace none", func(t *testing.T) {
		got, err := (&DB{}).workspaceFolder(t.Context(), "law")
		require.NoError(t, err)
		assert.False(t, got)
	})
}

func TestDB_UpdateFolder(t *testing.T) {
	t.Run("sealing a folder makes every change below it refused", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Seal: model.SealSealed}))
		err := database.UpdateLine(t.Context(), "src/main.go", 3, 3, "func Main() { x() }")
		assert.ErrorIs(t, err, seal.ErrSealed)
	})
	t.Run("only open lifts a seal", func(t *testing.T) {
		database, _ := sealedProject(t)
		err := database.UpdateFolder(t.Context(), &model.Folder{Path: "law", Seal: model.SealInherit})
		assert.ErrorContains(t, err, "only an explicit open lifts a seal")
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "law", Seal: model.SealOpen}))
		assert.NoError(t, database.UpdateLine(t.Context(), "law/a.go", 3, 3, "func A() { x() }"))
	})
	t.Run("inherit drops the own value of an open folder", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Seal: model.SealOpen}))
		assert.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Seal: model.SealInherit}))
	})
	t.Run("the seal is journaled", func(t *testing.T) {
		database, _ := sealedProject(t)
		before := database.History.Head(t.Context())
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Seal: model.SealSealed}))
		assert.Greater(t, database.History.Head(t.Context()), before)
	})
	t.Run("a file is refused with the command that seals one", func(t *testing.T) {
		database, _ := sealedProject(t)
		err := database.UpdateFolder(t.Context(), &model.Folder{Path: "src/main.go", Seal: model.SealSealed})
		assert.ErrorContains(t, err, "use: update file src/main.go --seal")
	})
	t.Run("no seal is nothing to change", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorContains(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src"}), "nothing to change")
	})
	t.Run("a missing folder is an error", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.Error(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "nope", Seal: model.SealSealed}))
	})
	t.Run("level and pipeline are set and inherited again", func(t *testing.T) {
		database, _ := sealedProject(t)
		ws := database.History.Workspace()
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Level: catalog.LevelEmbed, Pipeline: catalog.PipelineKnowledge}))
		a, err := ws.GetFolder(t.Context(), "src")
		require.NoError(t, err)
		assert.Equal(t, model.Folder{Path: "src", Level: "embed", LevelEffective: "embed", Pipeline: "knowledge", PipelineEffective: "knowledge"}, a)
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Level: knowledge.Inherit, Pipeline: knowledge.Inherit}))
		a, err = ws.GetFolder(t.Context(), "src")
		require.NoError(t, err)
		assert.Empty(t, a.Level)
		assert.Empty(t, a.Pipeline)
		assert.Equal(t, "struct", a.LevelEffective)
	})
	t.Run("the root is . and takes a level", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.UpdateFolder(t.Context(), &model.Folder{Path: ".", Level: catalog.LevelEmbed}))
		a, err := database.History.Workspace().GetFolder(t.Context(), "law")
		require.NoError(t, err)
		assert.Equal(t, "embed", a.LevelEffective)
	})
	t.Run("the root cannot be sealed", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorIs(t, database.UpdateFolder(t.Context(), &model.Folder{Path: ".", Seal: model.SealSealed}), store.ErrBadPath)
	})
	t.Run("every change is journaled once and the same value again is none", func(t *testing.T) {
		database, _ := sealedProject(t)
		f := &model.Folder{Path: "src", Level: catalog.LevelEnts, Pipeline: catalog.PipelineCode}
		before := database.History.Head(t.Context())
		require.NoError(t, database.UpdateFolder(t.Context(), f))
		after := database.History.Head(t.Context())
		assert.Equal(t, before+2, after, "one event for the level, one for the pipeline")
		require.NoError(t, database.UpdateFolder(t.Context(), f))
		assert.Equal(t, after, database.History.Head(t.Context()))
	})
	t.Run("an unknown value is refused and changes nothing", func(t *testing.T) {
		database, _ := sealedProject(t)
		before := database.History.Head(t.Context())
		err := database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Level: "deep"})
		assert.ErrorContains(t, err, "struct, ents, embed, inherit")
		err = database.UpdateFolder(t.Context(), &model.Folder{Path: "src", Pipeline: "text"})
		assert.Error(t, err)
		assert.Equal(t, before, database.History.Head(t.Context()))
	})
	t.Run("a level on a file is refused", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorContains(t, database.UpdateFolder(t.Context(), &model.Folder{Path: "src/main.go", Level: catalog.LevelEmbed}), "belong to folders")
	})
}

func TestDB_setSeal(t *testing.T) {
	t.Run("without the workspace nothing can be sealed", func(t *testing.T) {
		assert.ErrorContains(t, (&DB{}).setSeal(t.Context(), "src", model.SealSealed), "needs the knowledge workspace")
	})
	t.Run("a path outside the project is refused", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorIs(t, database.setSeal(t.Context(), filepath.Join("..", "elsewhere"), model.SealSealed), store.ErrBadPath)
	})
	t.Run("a path the workspace does not know yet says to index", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, os.MkdirAll("fresh", 0o755))
		assert.ErrorContains(t, database.setSeal(t.Context(), "fresh", model.SealSealed), "run 'index' first")
	})
	t.Run("an unknown seal is an error", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorContains(t, database.setSeal(t.Context(), "src", "half"), "unknown seal")
	})
	t.Run("a sealed file is refused, opened it is writable again", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.setSeal(t.Context(), "src/other.go", model.SealSealed))
		assert.ErrorIs(t, database.UpdateLine(t.Context(), "src/other.go", 3, 3, "func Other() { x() }"), seal.ErrSealed)
		require.NoError(t, database.setSeal(t.Context(), "src/other.go", model.SealOpen))
		assert.NoError(t, database.UpdateLine(t.Context(), "src/other.go", 3, 3, "func Other() { x() }"))
	})
}

func TestSealFlag(t *testing.T) {
	tests := []struct {
		seal string
		want string
	}{
		{model.SealSealed, "seal"},
		{model.SealOpen, "open"},
		{model.SealInherit, "inherit"},
	}
	for _, tt := range tests {
		t.Run(tt.seal, func(t *testing.T) {
			assert.Equal(t, tt.want, sealFlag(tt.seal))
		})
	}
}
