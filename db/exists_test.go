package db

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestExistsError_Error(t *testing.T) {
	t.Run("a file says it would be overwritten and how to confirm", func(t *testing.T) {
		msg := (&ExistsError{Path: "a.go"}).Error()
		assert.Contains(t, msg, "destination file a.go already exists")
		assert.Contains(t, msg, "if you really want to overwrite it use --force")
	})

	t.Run("a folder says it would be replaced with everything in it", func(t *testing.T) {
		msg := (&ExistsError{Path: "pkg", IsDir: true}).Error()
		assert.Contains(t, msg, "destination folder pkg already exists")
		assert.Contains(t, msg, "replace it with everything in it use --force")
	})

	t.Run("files of a folder copy are counted and the rest summed up", func(t *testing.T) {
		msg := (&ExistsError{Path: "out", Files: []string{"out/a", "out/b"}, More: 3}).Error()
		assert.Contains(t, msg, "5 file(s) in destination out already exist (out/a, out/b and 3 more)")
		assert.Contains(t, msg, "use --force")
	})
}

func TestPathInside(t *testing.T) {
	tests := []struct {
		name      string
		dir, path string
		want      bool
	}{
		{"the folder itself", "d", "d", true},
		{"a path below it", "d", "d/a/b", true},
		{"the parent", "d/a", "d", false},
		{"a sibling sharing a name prefix", "d/a", "d/ab", false},
		{"a name starting with two dots is still inside", "d", "d/..x", true},
		{"everything is inside the root", "", "d/a", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, pathInside(tt.dir, tt.path))
		})
	}
}

func TestSameEntry(t *testing.T) {
	e := store.Entry{Path: "a.go", Size: 3, Version: "v"}
	t.Run("one path is one entry", func(t *testing.T) {
		assert.True(t, sameEntry("a.go", "a.go", e, e))
	})
	t.Run("two spellings of one file differ only in case", func(t *testing.T) {
		assert.True(t, sameEntry("a.go", "A.go", e, store.Entry{Path: "A.go", Size: 3, Version: "v"}))
	})
	t.Run("two files are two entries", func(t *testing.T) {
		assert.False(t, sameEntry("a.go", "A.go", e, store.Entry{Path: "A.go", Size: 3, Version: "w"}))
		assert.False(t, sameEntry("a.go", "b.go", e, e))
	})
}

func TestKindName(t *testing.T) {
	t.Run("a folder", func(t *testing.T) {
		assert.Equal(t, "folder", kindName(true))
	})
	t.Run("a file", func(t *testing.T) {
		assert.Equal(t, "file", kindName(false))
	})
}

func TestDB_conflicts(t *testing.T) {
	database := dbOn(t, newStore(t))
	writeStore(t, database.Layout.Store, map[string]string{
		"src/a.txt": "a", "src/sub/b.txt": "b", "src/new.txt": "n", "dst/a.txt": "old", "dst/sub/b.txt": "old",
	})
	t.Run("lists the files whose counterpart exists, not the folders", func(t *testing.T) {
		found, err := database.conflicts(t.Context(), "src", "dst")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"dst/a.txt", "dst/sub/b.txt"}, found)
	})
	t.Run("a missing destination has no conflicts", func(t *testing.T) {
		found, err := database.conflicts(t.Context(), "src", "none")
		require.NoError(t, err)
		assert.Empty(t, found)
	})
	t.Run("a missing source is an error", func(t *testing.T) {
		_, err := database.conflicts(t.Context(), "none", "dst")
		assert.Error(t, err)
	})
}

func TestDB_clearDestination(t *testing.T) {
	t.Run("a free destination needs nothing", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		src := filepath.Join(dir, "src.go")
		writeTestFile(t, src, "package a\n")
		info, err := database.Layout.Store.Stat(t.Context(), src)
		require.NoError(t, err)
		assert.NoError(t, database.clearDestination(t.Context(), src, filepath.Join(dir, "free.go"), info, false))
		assert.FileExists(t, src)
	})

	t.Run("an existing file is an ExistsError without force", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		src, dst := filepath.Join(dir, "src.go"), filepath.Join(dir, "dst.go")
		writeTestFile(t, src, "package a\n")
		writeTestFile(t, dst, "package b\n")
		info, err := database.Layout.Store.Stat(t.Context(), src)
		require.NoError(t, err)
		var exists *ExistsError
		require.ErrorAs(t, database.clearDestination(t.Context(), src, dst, info, false), &exists)
		assert.Equal(t, dst, exists.Path)
		assert.FileExists(t, dst)
	})

	t.Run("force deletes an existing file", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		src, dst := filepath.Join(dir, "src.go"), filepath.Join(dir, "dst.go")
		writeTestFile(t, src, "package a\n")
		writeTestFile(t, dst, "package b\n")
		info, err := database.Layout.Store.Stat(t.Context(), src)
		require.NoError(t, err)
		require.NoError(t, database.clearDestination(t.Context(), src, dst, info, true))
		assert.NoFileExists(t, dst)
	})
	t.Run("through a move", func(t *testing.T) {
		t.Run("file", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			src, dst := filepath.Join(dir, "src.go"), filepath.Join(dir, "dst.go")
			writeTestFile(t, src, "package a\n\nfunc Src() {}\n")
			writeTestFile(t, dst, "package a\n\nfunc Dst() {}\n")

			_, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
			var exists *ExistsError
			require.True(t, errors.As(err, &exists), "got %v", err)
			assert.False(t, exists.IsDir)
			assert.Contains(t, readFile(t, src), "Src", "nothing moved")
			assert.Contains(t, readFile(t, dst), "Dst", "nothing replaced")

			t.Run("force replaces it, and going back to before the move brings both files back", func(t *testing.T) {
				require.NoError(t, database.History.CreateMarker(t.Context(), "before-move"))
				_, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{Force: true})
				require.NoError(t, err)
				assert.Contains(t, readFile(t, dst), "Src")
				_, statErr := os.Stat(src)
				assert.True(t, os.IsNotExist(statErr))

				_, err = database.RevertMarker(t.Context(), "before-move")
				require.NoError(t, err)
				assert.Contains(t, readFile(t, src), "Src")
				assert.Contains(t, readFile(t, dst), "Dst", "the replaced file is back")
			})
		})

		t.Run("folder", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			src, dst := filepath.Join(dir, "old"), filepath.Join(dir, "new")
			writeTestFile(t, filepath.Join(src, "a.go"), "package a\n\nfunc A() {}\n")
			writeTestFile(t, filepath.Join(dst, "keep.go"), "package k\n\nfunc Keep() {}\n")

			_, err := database.MoveFolder(t.Context(), src, dst, model.MoveOptions{})
			var exists *ExistsError
			require.True(t, errors.As(err, &exists), "got %v", err)
			assert.True(t, exists.IsDir)
			assert.FileExists(t, filepath.Join(dst, "keep.go"))
			assert.FileExists(t, filepath.Join(src, "a.go"))

			_, err = database.MoveFolder(t.Context(), src, dst, model.MoveOptions{Force: true})
			require.NoError(t, err)
			assert.FileExists(t, filepath.Join(dst, "a.go"))
			_, statErr := os.Stat(filepath.Join(dst, "keep.go"))
			assert.True(t, os.IsNotExist(statErr), "force replaces the folder, it does not merge into it")
		})

		t.Run("a file never replaces a folder or the other way round, force or not", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			file, folder := filepath.Join(dir, "f.go"), filepath.Join(dir, "d")
			writeTestFile(t, file, "package a\n")
			writeTestFile(t, filepath.Join(folder, "x.go"), "package x\n")
			for _, force := range []bool{false, true} {
				_, err := database.MoveFile(t.Context(), file, folder, model.MoveOptions{Force: force})
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "--force", "force does not help here")
				assert.Contains(t, err.Error(), "cannot replace")
				_, err = database.MoveFolder(t.Context(), folder, file, model.MoveOptions{Force: force})
				require.Error(t, err)
			}
			assert.FileExists(t, file)
			assert.FileExists(t, filepath.Join(folder, "x.go"))
		})

		t.Run("a folder cannot replace one that lies around it", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			outer, inner := filepath.Join(dir, "outer"), filepath.Join(dir, "outer", "inner")
			writeTestFile(t, filepath.Join(inner, "x.go"), "package x\n")
			_, err := database.MoveFolder(t.Context(), inner, outer, model.MoveOptions{Force: true})
			require.Error(t, err)
			assert.FileExists(t, filepath.Join(inner, "x.go"), "nothing was deleted")
		})

		t.Run("renaming a file to a different spelling of its own name is not a conflict", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			a, b := filepath.Join(dir, "readme.md"), filepath.Join(dir, "README.md")
			writeTestFile(t, a, "# x\n")
			_, err := database.MoveFile(t.Context(), a, b, model.MoveOptions{})
			require.NoError(t, err)
			assert.FileExists(t, b)
		})
	})
}

func TestDB_requireKind(t *testing.T) {
	database, _ := setupTestDB(t)
	writeStore(t, database.Layout.Store, map[string]string{"lib2/a.go": "package a\n"})
	dir, file := "lib2", "lib2/a.go"

	t.Run("a file passes the file check", func(t *testing.T) {
		info, err := database.requireKind(t.Context(), "move", file, "b.go", kindName(false))
		require.NoError(t, err)
		assert.False(t, info.Dir)
	})
	t.Run("a folder passes the folder check", func(t *testing.T) {
		_, err := database.requireKind(t.Context(), "copy", dir, "lib", kindName(true))
		assert.NoError(t, err)
	})
	t.Run("a folder given to the file command names the folder command", func(t *testing.T) {
		_, err := database.requireKind(t.Context(), "copy", dir, "lib", kindName(false))
		assert.ErrorContains(t, err, dir+" is a folder")
		assert.ErrorContains(t, err, "copy folder "+dir+" --to lib")
	})
	t.Run("a file given to the folder command names the file command", func(t *testing.T) {
		_, err := database.requireKind(t.Context(), "move", file, "b.go", kindName(true))
		assert.ErrorContains(t, err, file+" is a file")
		assert.ErrorContains(t, err, "move file "+file+" --to b.go")
	})
	t.Run("a missing source is an error that names it", func(t *testing.T) {
		_, err := database.requireKind(t.Context(), "move", "nope", "b", kindName(false))
		assert.ErrorContains(t, err, "failed to stat source")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestExistsError_Unwrap(t *testing.T) {
	t.Run("is model.ErrExists", func(t *testing.T) {
		assert.ErrorIs(t, &ExistsError{Path: "a.go"}, model.ErrExists)
	})
}
