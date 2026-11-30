package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

func TestMiner_CreateFolder(t *testing.T) {
	m := project(t)
	t.Run("creates the folder with its parents", func(t *testing.T) {
		f, err := m.CreateFolder(t.Context(), &model.Folder{Path: "a/b"})
		require.NoError(t, err)
		assert.Equal(t, "a/b", f.Path)
		e, err := m.layout.Store.Stat(t.Context(), "a/b")
		require.NoError(t, err)
		assert.True(t, e.Dir)
	})
	t.Run("a folder without a path is invalid", func(t *testing.T) {
		_, err := m.CreateFolder(t.Context(), &model.Folder{})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateFolder(t *testing.T) {
	m := project(t)
	t.Run("sets the level, the pipeline and the head flag", func(t *testing.T) {
		f, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "embed", Pipeline: "knowledge", Head: "on"})
		require.NoError(t, err)
		assert.Equal(t, "embed", f.Level)
		assert.Equal(t, "embed", f.LevelEffective)
		assert.Equal(t, "knowledge", f.Pipeline)
		assert.Equal(t, "on", f.Head)
	})
	t.Run("inherit drops the folder's own value", func(t *testing.T) {
		f, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "inherit"})
		require.NoError(t, err)
		assert.Empty(t, f.Level)
		assert.Equal(t, "knowledge", f.Pipeline, "what is not named stays")
	})
	t.Run("a sealed folder refuses changes below it", func(t *testing.T) {
		_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "lib", Seal: model.SealSealed})
		require.NoError(t, err)
		_, err = m.UpdateFile(t.Context(), &model.File{Path: "lib/lib.go", Content: "package lib\n"})
		assert.Error(t, err)
	})
	t.Run("the scope of handed in documents, a folder of the workspace only, takes a level", func(t *testing.T) {
		_, err := m.CreateDoc(t.Context(), &model.Doc{Scope: "support", Origin: "tickets/1", Atoms: []model.DocAtom{{Text: "The login fails."}}})
		require.NoError(t, err)
		f, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "support", Level: "embed"})
		require.NoError(t, err)
		assert.Equal(t, "embed", f.LevelEffective)
		assert.Empty(t, f.Entries)
	})
	t.Run("a folder neither the store nor the workspace knows is not found", func(t *testing.T) {
		_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "nowhere", Level: "embed"})
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("an unknown value is invalid", func(t *testing.T) {
		_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "deep"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("nothing to change is invalid", func(t *testing.T) {
		_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteFolder(t *testing.T) {
	m := project(t)
	t.Run("deletes the folder with everything below it", func(t *testing.T) {
		require.NoError(t, m.DeleteFolder(t.Context(), "lib"))
		_, err := m.layout.Store.Stat(t.Context(), "lib/lib.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestMiner_GetFolder(t *testing.T) {
	m := project(t)
	t.Run("the entries, folders first, with the attributes", func(t *testing.T) {
		f, err := m.GetFolder(t.Context(), "", model.FolderOptions{})
		require.NoError(t, err)
		require.NotEmpty(t, f.Entries)
		assert.True(t, f.Entries[0].Dir)
		assert.Equal(t, "struct", f.LevelEffective)
		var lib model.Entry
		for _, e := range f.Entries {
			if e.Path == "lib" {
				lib = e
			}
		}
		assert.Equal(t, model.Entry{Path: "lib", Dir: true, Items: 1}, lib)
	})
	t.Run("a project without a workspace has entries only", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "a.go", []byte("package a\n")))
		f, err := open(t, st).GetFolder(t.Context(), "", model.FolderOptions{})
		require.NoError(t, err)
		assert.Equal(t, &model.Folder{Entries: []model.Entry{{Path: "a.go", Size: 10}}}, f)
	})
	t.Run("recursive is the tree below it, noise folders not descended into", func(t *testing.T) {
		require.NoError(t, m.layout.Store.Write(t.Context(), "lib/node_modules/x/y.js", []byte("y\n")))
		f, err := m.GetFolder(t.Context(), "lib", model.FolderOptions{Recursive: true})
		require.NoError(t, err)
		byPath := map[string]model.Entry{}
		for _, e := range f.Entries {
			byPath[e.Path] = e
		}
		assert.Equal(t, model.Entry{Path: "lib/node_modules", Dir: true, Items: 1, Skipped: true}, byPath["lib/node_modules"])
		f, err = m.GetFolder(t.Context(), "lib", model.FolderOptions{Recursive: true, All: true})
		require.NoError(t, err)
		for _, e := range f.Entries {
			if e.Path == "lib/node_modules" {
				require.Len(t, e.Children, 1)
				assert.Equal(t, []model.Entry{{Path: "lib/node_modules/x/y.js", Size: 2}}, e.Children[0].Children)
			}
		}
	})
	t.Run("a missing folder is not found", func(t *testing.T) {
		_, err := m.GetFolder(t.Context(), "nope", model.FolderOptions{})
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestMiner_entries(t *testing.T) {
	m := project(t)
	t.Run("one level without recursive", func(t *testing.T) {
		got, err := m.entries(t.Context(), "lib", false, nil)
		require.NoError(t, err)
		for _, e := range got {
			assert.Empty(t, e.Children, e.Path)
		}
	})
	t.Run("a folder in the noise set is skipped", func(t *testing.T) {
		got, err := m.entries(t.Context(), "", true, db.IgnoreSet{"lib": true})
		require.NoError(t, err)
		for _, e := range got {
			if e.Path == "lib" {
				assert.True(t, e.Skipped)
				assert.Empty(t, e.Children)
			}
		}
	})
}

func TestMiner_ListFolder(t *testing.T) {
	m := project(t)
	_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "embed"})
	require.NoError(t, err)
	t.Run("every folder the workspace knows", func(t *testing.T) {
		all, err := m.ListFolder(t.Context(), model.FolderFilter{})
		require.NoError(t, err)
		var got []string
		for _, f := range all {
			got = append(got, f.Path)
		}
		assert.Equal(t, []string{"", "docs", "lib"}, got)
	})
	t.Run("own keeps the folders that set an attribute", func(t *testing.T) {
		own, err := m.ListFolder(t.Context(), model.FolderFilter{Own: true})
		require.NoError(t, err)
		require.Len(t, own, 1)
		assert.Equal(t, "docs", own[0].Path)
	})
	t.Run("a project without a workspace has none", func(t *testing.T) {
		got, err := open(t, newStore(t)).ListFolder(t.Context(), model.FolderFilter{})
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestMiner_MoveFolder(t *testing.T) {
	m := project(t)
	t.Run("renames the folder with its files", func(t *testing.T) {
		_, err := m.MoveFolder(t.Context(), "docs", "notes", model.MoveOptions{})
		require.NoError(t, err)
		assert.Contains(t, read(t, m, "notes/a.md"), "Mieter")
	})
}

func TestMiner_CopyFolder(t *testing.T) {
	m := project(t)
	t.Run("copies the folder with its files", func(t *testing.T) {
		require.NoError(t, m.CopyFolder(t.Context(), "lib", "lib2", model.CopyOptions{}))
		assert.Equal(t, read(t, m, "lib/lib.go"), read(t, m, "lib2/lib.go"))
	})
}
