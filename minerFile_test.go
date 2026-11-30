package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// paths are the paths of files.
func paths(files []model.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

func TestMiner_CreateFile(t *testing.T) {
	m := project(t)
	t.Run("writes the file, records it and parses it", func(t *testing.T) {
		f, err := m.CreateFile(t.Context(), &model.File{Path: "lib/new.go", Content: "package lib\n\nfunc New() {}\n"})
		require.NoError(t, err)
		assert.Equal(t, "lib/new.go", f.Path)
		assert.Equal(t, "package lib\n\nfunc New() {}\n", read(t, m, "lib/new.go"))
		_, err = m.GetFunction(t.Context(), "New")
		assert.NoError(t, err)
		changes, err := m.ListChange(t.Context(), model.ChangeFilter{Path: "lib/new.go"})
		require.NoError(t, err)
		assert.Len(t, changes, 1)
	})
	t.Run("a file that is there is refused without Force", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Path: "README.md", Content: "x"})
		var exists *db.ExistsError
		assert.ErrorAs(t, err, &exists)
	})
	t.Run("Force replaces it", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Path: "README.md", Content: "# new\n", Force: true})
		require.NoError(t, err)
		assert.Equal(t, "# new\n", read(t, m, "README.md"))
	})
	t.Run("a file without a path is invalid", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Content: "x"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateFile(t *testing.T) {
	m := project(t)
	t.Run("replaces the content as given", func(t *testing.T) {
		f, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "# changed\n"})
		require.NoError(t, err)
		assert.Equal(t, "# changed\n", f.Content)
		assert.Equal(t, "# changed\n", read(t, m, "README.md"))
	})
	t.Run("a seal makes the file refuse changes until it is opened", func(t *testing.T) {
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Seal: model.SealSealed})
		require.NoError(t, err)
		_, err = m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "x"})
		assert.Error(t, err)
		_, err = m.UpdateFile(t.Context(), &model.File{Path: "README.md", Seal: model.SealOpen})
		require.NoError(t, err)
		_, err = m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "x"})
		assert.NoError(t, err)
	})
	t.Run("content and a seal together are invalid", func(t *testing.T) {
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "x", Seal: model.SealSealed})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteFile(t *testing.T) {
	m := project(t)
	t.Run("the file and its declarations are gone", func(t *testing.T) {
		require.NoError(t, m.DeleteFile(t.Context(), "lib/lib.go"))
		_, err := m.layout.Store.Stat(t.Context(), "lib/lib.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
		_, err = m.GetFunction(t.Context(), "Helper")
		assert.Error(t, err)
	})
}

func TestMiner_GetFile(t *testing.T) {
	m := project(t)
	t.Run("reads the content and the size", func(t *testing.T) {
		f, err := m.GetFile(t.Context(), "README.md")
		require.NoError(t, err)
		assert.Equal(t, &model.File{Path: "README.md", Content: "# demo\n", Size: 7, Describable: true}, f)
	})
	t.Run("a folder is not a file", func(t *testing.T) {
		_, err := m.GetFile(t.Context(), "lib")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a missing file is not found", func(t *testing.T) {
		_, err := m.GetFile(t.Context(), "nope.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestMiner_ListFile(t *testing.T) {
	m := project(t)
	t.Run("the files directly in a folder", func(t *testing.T) {
		files, err := m.ListFile(t.Context(), model.FileFilter{})
		require.NoError(t, err)
		assert.Equal(t, []string{"README.md", "go.mod", "main.go"}, paths(files))
	})
	t.Run("recursive lists the files below it, without the data folder", func(t *testing.T) {
		files, err := m.ListFile(t.Context(), model.FileFilter{Recursive: true})
		require.NoError(t, err)
		assert.Equal(t, []string{"README.md", "docs/a.md", "go.mod", "lib/lib.go", "main.go"}, paths(files))
	})
	t.Run("a folder lists its own files", func(t *testing.T) {
		files, err := m.ListFile(t.Context(), model.FileFilter{Folder: "lib"})
		require.NoError(t, err)
		assert.Equal(t, []string{"lib/lib.go"}, paths(files))
	})
	t.Run("all lists what the store holds, the data folder too", func(t *testing.T) {
		files, err := m.ListFile(t.Context(), model.FileFilter{Recursive: true, All: true})
		require.NoError(t, err)
		assert.Contains(t, paths(files), ".miner/blacklist")
	})
}

func TestMiner_walker(t *testing.T) {
	m := project(t)
	require.NoError(t, m.layout.Store.Write(t.Context(), "lib/lib_test.go", []byte("package lib\n")))
	t.Run("finds test files and leaves the data folder out", func(t *testing.T) {
		w, err := m.walker(t.Context())
		require.NoError(t, err)
		var got []string
		require.NoError(t, w.WalkFiles(t.Context(), "", func(e store.Entry) error {
			got = append(got, e.Path)
			return nil
		}))
		assert.Contains(t, got, "lib/lib_test.go")
		assert.NotContains(t, got, ".miner/blacklist")
	})
}

func TestMiner_MoveFile(t *testing.T) {
	m := project(t)
	t.Run("renames the file", func(t *testing.T) {
		_, err := m.MoveFile(t.Context(), "README.md", "docs/README.md", model.MoveOptions{})
		require.NoError(t, err)
		assert.Equal(t, "# demo\n", read(t, m, "docs/README.md"))
	})
	t.Run("an existing destination is refused without Force", func(t *testing.T) {
		_, err := m.MoveFile(t.Context(), "go.mod", "main.go", model.MoveOptions{})
		var exists *db.ExistsError
		assert.ErrorAs(t, err, &exists)
	})
}

func TestMiner_CopyFile(t *testing.T) {
	m := project(t)
	t.Run("copies the file", func(t *testing.T) {
		require.NoError(t, m.CopyFile(t.Context(), "README.md", "COPY.md", model.CopyOptions{}))
		assert.Equal(t, "# demo\n", read(t, m, "COPY.md"))
	})
	t.Run("Force replaces the destination", func(t *testing.T) {
		require.NoError(t, m.CopyFile(t.Context(), "go.mod", "COPY.md", model.CopyOptions{Force: true}))
		assert.Equal(t, "module demo\n", read(t, m, "COPY.md"))
	})
}
