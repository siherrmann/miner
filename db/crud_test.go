package db

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_CreateFile(t *testing.T) {
	t.Run("creates the file and records it", func(t *testing.T) {
		st := newStore(t)
		database := historyOn(t, st)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "pkg/a.go", Content: "package pkg\n\nfunc A() {}\n"}))
		assert.Equal(t, "package pkg\n\nfunc A() {}\n", readStore(t, st, "pkg/a.go"))
		assert.Equal(t, "pkg/a.go", database.findNode("A").FilePath)
		op, p := lastOp(t, database)
		assert.Equal(t, model.OpCreate, op)
		assert.Equal(t, "pkg/a.go", p)
	})

	database, tempDir := setupTestDB(t)

	t.Run("Success", func(t *testing.T) {
		filePath := filepath.Join(tempDir, "test.go")
		content := `package main
		func main() {
			var a = 1
		}`
		err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
		require.NoError(t, err)

		node := database.findNode("main")
		require.NotNil(t, node)
		assert.Equal(t, "func", node.Type)
		assert.Equal(t, "main", node.Name)
	})

	t.Run("SuccessNested", func(t *testing.T) {
		filePath := filepath.Join(tempDir, "nested", "dir", "test.go")
		content := "package main\nfunc nested() {}"
		err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
		require.NoError(t, err)

		node := database.findNode("nested")
		require.NotNil(t, node)
	})

	// A write is exactly what it is given: no formatting and no import fixing, for any language.
	t.Run("WritesContentExactlyAsGiven", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "messy.go")
		messy := "package main\nimport \"fmt\"\nfunc   main() {\nprintln(\"hi\")\n}\n"

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: messy}))

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, messy, string(content))
	})
	// A non-Go file is written the same way.
	t.Run("NonGoFileUntouched", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "notes.py")

		raw := "def   greet( ):\n  print(  'hi'  )\n"
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: raw}))

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, raw, string(content))
	})
	// TestCreateFile_UnparsableGoFallsBackUnformatted confirms a syntactically
	// broken .go write is never blocked by formatting -- it's written as-is so
	// a build/verifier step can surface the real error, rather than this call
	// silently swallowing the mutation.
	t.Run("UnparsableGoFallsBackUnformatted", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "broken.go")

		broken := "package main\nfunc main( {\n"
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: broken}))

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Equal(t, broken, string(content), "unparsable Go must be written unformatted, not blocked")
	})
	t.Run("RefusesOutsideProjectRoot", func(t *testing.T) {
		database, _ := setupTestDB(t)
		outside := filepath.Join("..", "escaped.go")

		err := database.CreateFile(t.Context(), &model.File{Path: outside, Content: "package main\nfunc main() {}"})
		require.Error(t, err)
		assert.ErrorIs(t, err, store.ErrBadPath)
		_, statErr := os.Stat(outside)
		assert.True(t, os.IsNotExist(statErr), "file must not have been created")
	})
	t.Run("refuses an existing file", func(t *testing.T) {
		t.Run("an existing file is refused and left untouched", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			path := filepath.Join(dir, "a.go")
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc One() {}\n"}))

			err := database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc Two() {}\n"})
			var exists *ExistsError
			require.True(t, errors.As(err, &exists), "got %v", err)
			assert.Contains(t, readFile(t, path), "One", "the file is untouched")
		})

		t.Run("a new file needs no force", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "b.go"), Content: "package a\n\nfunc B() {}\n"}))
		})
	})
	t.Run("with Force", func(t *testing.T) {
		t.Run("force replaces it and the history can bring the old content back", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			path := filepath.Join(dir, "a.go")
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc One() {}\n"}))

			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc Two() {}\n", Force: true}))
			assert.Contains(t, readFile(t, path), "Two")
			recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: path})
			require.NoError(t, err)
			_, err = database.RevertChange(t.Context(), recs[len(recs)-1].Seq)
			require.NoError(t, err)
			assert.Contains(t, readFile(t, path), "One", "reverting the forced create restores what was there")
		})

		t.Run("a new file is created", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			path := filepath.Join(dir, "new.go")
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n", Force: true}))
			assert.Equal(t, "package a\n", readFile(t, path))
		})
	})
	t.Run("what is in the way", func(t *testing.T) {
		t.Run("a folder in the way is not a file to replace, force or not", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
			assert.ErrorContains(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "sub"), Content: "x"}), "is a folder")
			assert.ErrorContains(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "sub"), Content: "x", Force: true}), "is a folder")
		})

		t.Run("an existing file without overwrite is an ExistsError", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			path := filepath.Join(dir, "a.go")
			writeTestFile(t, path, "package a\n")
			var exists *ExistsError
			assert.ErrorAs(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package b\n"}), &exists)
		})
	})
}

func TestDB_CreateFolder(t *testing.T) {
	t.Run("creates the folder", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, dbOn(t, st).CreateFolder(t.Context(), "a/b"))
		e, err := st.Stat(t.Context(), "a/b")
		require.NoError(t, err)
		assert.True(t, e.Dir)
	})

	database, tempDir := setupTestDB(t)
	dirPath := filepath.Join(tempDir, "a", "b", "c")

	t.Run("creates the missing parents", func(t *testing.T) {
		require.NoError(t, database.CreateFolder(t.Context(), dirPath))
		info, err := os.Stat(dirPath)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
	})

	t.Run("RefusesOutsideProjectRoot", func(t *testing.T) {
		database, _ := setupTestDB(t)
		outside := filepath.Join("..", "escaped-dir")

		err := database.CreateFolder(t.Context(), outside)
		require.Error(t, err)
		_, statErr := os.Stat(outside)
		assert.True(t, os.IsNotExist(statErr), "directory must not have been created")
	})
}

func TestDB_CopyFile(t *testing.T) {
	t.Run("copies the file and records it", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"a.go": "package a\n\nfunc A() {}\n"})
		database := historyOn(t, st)
		require.NoError(t, database.CopyFile(t.Context(), "a.go", "b/a.go", model.CopyOptions{}))
		assert.Equal(t, "package a\n\nfunc A() {}\n", readStore(t, st, "b/a.go"))
		assert.Len(t, database.nodesNamed("A"), 1, "the copy is parsed")
		op, p := lastOp(t, database)
		assert.Equal(t, model.OpCreate, op)
		assert.Equal(t, "b/a.go", p)
	})

	database, tempDir := setupTestDB(t)
	src := filepath.Join(tempDir, "src.go")
	dst := filepath.Join(tempDir, "dst.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc srcFunc() {}"}))

	t.Run("Success", func(t *testing.T) {
		require.NoError(t, database.CopyFile(t.Context(), src, dst, model.CopyOptions{}))

		content, err := os.ReadFile(dst)
		require.NoError(t, err)
		assert.Contains(t, string(content), "srcFunc")

		// Both copies are now in the graph.
		assert.NotNil(t, database.findNode("srcFunc"))
		srcStillThere, err := os.ReadFile(src)
		require.NoError(t, err)
		assert.Contains(t, string(srcStillThere), "srcFunc")
	})

	t.Run("RefusesExistingDestinationWithoutOverwrite", func(t *testing.T) {
		err := database.CopyFile(t.Context(), src, dst, model.CopyOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already exists")
	})

	t.Run("OverwriteSucceeds", func(t *testing.T) {
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc srcFunc() { println(\"v2\") }", Force: true}))
		require.NoError(t, database.CopyFile(t.Context(), src, dst, model.CopyOptions{Force: true}))
		content, err := os.ReadFile(dst)
		require.NoError(t, err)
		assert.Contains(t, string(content), "v2")
	})

	t.Run("RefusesWhenDestinationOutsideProjectRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		src := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc main() {}"}))
		dst := filepath.Join("..", "exfiltrated.go")

		err := database.CopyFile(t.Context(), src, dst, model.CopyOptions{})
		require.Error(t, err)
		_, statErr := os.Stat(dst)
		assert.True(t, os.IsNotExist(statErr))
	})
	t.Run("an existing destination", func(t *testing.T) {
		t.Run("an existing file is refused, and force overwrites it into the history", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			src, dst := filepath.Join(dir, "s.go"), filepath.Join(dir, "d.go")
			writeTestFile(t, src, "package a\n\nfunc S() {}\n")
			writeTestFile(t, dst, "package a\n\nfunc D() {}\n")
			var exists *ExistsError
			require.True(t, errors.As(database.CopyFile(t.Context(), src, dst, model.CopyOptions{}), &exists))
			assert.Contains(t, readFile(t, dst), "D")

			require.NoError(t, database.CopyFile(t.Context(), src, dst, model.CopyOptions{Force: true}))
			assert.Contains(t, readFile(t, dst), "S")
			recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: dst})
			require.NoError(t, err)
			_, err = database.RevertChange(t.Context(), recs[len(recs)-1].Seq)
			require.NoError(t, err)
			assert.Contains(t, readFile(t, dst), "D", "the overwritten content is in the history")
		})

		t.Run("a file onto itself", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			p := filepath.Join(dir, "same.go")
			writeTestFile(t, p, "package a\n")
			assert.ErrorContains(t, database.CopyFile(t.Context(), p, p, model.CopyOptions{Force: true}), "same file")
		})
	})
	t.Run("a folder is refused with the command that copies one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		writeTestFile(t, filepath.Join(dir, "pkg", "a.go"), "package pkg\n")
		err := database.CopyFile(t.Context(), filepath.Join(dir, "pkg"), filepath.Join(dir, "lib"), model.CopyOptions{})
		assert.ErrorContains(t, err, "is a folder -- use: copy folder")
	})
}

func TestDB_CopyFolder(t *testing.T) {
	t.Run("copies the folder", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"src/a.go": "package a\n", "src/sub/b.go": "package b\n"})
		require.NoError(t, st.MkdirAll(t.Context(), "src/empty"))
		database := historyOn(t, st)
		require.NoError(t, database.CopyFolder(t.Context(), "src", "dst", model.CopyOptions{}))
		assert.Equal(t, "package b\n", readStore(t, st, "dst/sub/b.go"))
		assert.Equal(t, "package a\n", readStore(t, st, "src/a.go"), "the source stays")
		e, err := st.Stat(t.Context(), "dst/empty")
		require.NoError(t, err)
		assert.True(t, e.Dir, "an empty folder is copied too")
	})
	t.Run("a folder is not copied into itself", func(t *testing.T) {
		database, _ := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "src/a.go", Content: "package a\n"}))
		assert.ErrorContains(t, database.CopyFolder(t.Context(), "src", "src/inner", model.CopyOptions{}), "into itself")
	})
	setup := func(t *testing.T) (*DB, string, string) {
		database, tempDir := setupTestDB(t)
		srcDir := filepath.Join(tempDir, "srcdir")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "a.go"), Content: "package main\nfunc dirFuncA() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "sub", "b.go"), Content: "package main\nfunc dirFuncB() {}"}))
		return database, tempDir, srcDir
	}
	t.Run("CopiesTreeAndIndexesIt", func(t *testing.T) {
		database, tempDir, srcDir := setup(t)
		dstDir := filepath.Join(tempDir, "dstdir")
		require.NoError(t, database.CopyFolder(t.Context(), srcDir, dstDir, model.CopyOptions{}))

		_, err := os.Stat(filepath.Join(dstDir, "a.go"))
		require.NoError(t, err)
		_, err = os.Stat(filepath.Join(dstDir, "sub", "b.go"))
		require.NoError(t, err)
		assert.NotNil(t, database.findNode("dirFuncA"))
		assert.NotNil(t, database.findNode("dirFuncB"))
	})
	t.Run("RefusesToOverwriteWithoutFlag", func(t *testing.T) {
		database, tempDir, srcDir := setup(t)
		dstDir := filepath.Join(tempDir, "dstdir")
		require.NoError(t, database.CopyFolder(t.Context(), srcDir, dstDir, model.CopyOptions{}))
		assert.Error(t, database.CopyFolder(t.Context(), srcDir, dstDir, model.CopyOptions{}))
	})
	t.Run("OverwritesWithFlag", func(t *testing.T) {
		database, tempDir, srcDir := setup(t)
		dstDir := filepath.Join(tempDir, "dstdir")
		require.NoError(t, database.CopyFolder(t.Context(), srcDir, dstDir, model.CopyOptions{}))
		require.NoError(t, os.WriteFile(filepath.Join(dstDir, "a.go"), []byte("package main\n// stale\n"), 0644))
		require.NoError(t, database.CopyFolder(t.Context(), srcDir, dstDir, model.CopyOptions{Force: true}))
		got, err := os.ReadFile(filepath.Join(dstDir, "a.go"))
		require.NoError(t, err)
		assert.Contains(t, string(got), "dirFuncA")
	})
	t.Run("RefusesSourceOutsideRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		outside := filepath.Join("..", "outside-src")
		require.NoError(t, os.MkdirAll(outside, 0o755))
		t.Cleanup(func() { os.RemoveAll(outside) })
		assert.Error(t, database.CopyFolder(t.Context(), outside, filepath.Join(tempDir, "dst"), model.CopyOptions{}))
	})
	t.Run("RefusesDestinationOutsideRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		srcDir := filepath.Join(tempDir, "srcdir")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "a.go"), Content: "package main\nfunc dirFuncA() {}"}))
		outside := filepath.Join("..", "outside-dst")
		assert.Error(t, database.CopyFolder(t.Context(), srcDir, outside, model.CopyOptions{}))
		_, err := os.Stat(outside)
		assert.True(t, os.IsNotExist(err))
	})
	t.Run("an existing destination", func(t *testing.T) {
		t.Run("a folder is checked as a whole before the first file is copied", func(t *testing.T) {
			database, dir := setupHistoryDB(t)
			src, dst := filepath.Join(dir, "from"), filepath.Join(dir, "to")
			for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				writeTestFile(t, filepath.Join(src, n+".txt"), n)
				writeTestFile(t, filepath.Join(dst, n+".txt"), "old "+n)
			}
			writeTestFile(t, filepath.Join(src, "new.txt"), "new")

			err := database.CopyFolder(t.Context(), src, dst, model.CopyOptions{})
			var exists *ExistsError
			require.True(t, errors.As(err, &exists), "got %v", err)
			assert.Len(t, exists.Files, maxListedConflicts)
			assert.Equal(t, 2, exists.More, "seven files exist, five are named")
			assert.NoFileExists(t, filepath.Join(dst, "new.txt"), "a copy that stops halfway would have left this behind")
			assert.Equal(t, "old a", readFile(t, filepath.Join(dst, "a.txt")))

			require.NoError(t, database.CopyFolder(t.Context(), src, dst, model.CopyOptions{Force: true}))
			assert.Equal(t, "a", readFile(t, filepath.Join(dst, "a.txt")))
			assert.FileExists(t, filepath.Join(dst, "new.txt"))
			assert.True(t, strings.Contains(err.Error(), "use --force"))
		})
	})
	t.Run("a file is refused with the command that copies one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		writeTestFile(t, filepath.Join(dir, "a.go"), "package a\n")
		err := database.CopyFolder(t.Context(), filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go"), model.CopyOptions{})
		assert.ErrorContains(t, err, "is a file -- use: copy file")
		assert.NoFileExists(t, filepath.Join(dir, "b.go"))
	})
}

func TestDB_UpdateLine(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	initialContent := `package main
func main() {
	var a = 1
	var b = 2
}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: initialContent})
	require.NoError(t, err)
	t.Run("SuccessReplace", func(t *testing.T) {
		err := database.UpdateLine(t.Context(), filePath, 3, 3, "\tvar a = 10")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		assert.Contains(t, string(content), "var a = 10")
		assert.NotContains(t, string(content), "var a = 1\n")
	})

	t.Run("SuccessDelete", func(t *testing.T) {
		err := database.UpdateLine(t.Context(), filePath, 4, 4, "")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		assert.NotContains(t, string(content), "var b = 2")
	})

	t.Run("SuccessInsert", func(t *testing.T) {
		// Replace the "var a" line with two lines
		err := database.UpdateLine(t.Context(), filePath, 3, 3, "\tvar a = 10\n\tvar c = 3")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		assert.Contains(t, string(content), "var c = 3")
	})

	t.Run("a trailing newline ends the last new line and adds no empty one", func(t *testing.T) {
		require.NoError(t, database.UpdateLine(t.Context(), filePath, 1, 1, "package main\n"))
		content, _ := os.ReadFile(filePath)
		assert.True(t, strings.HasPrefix(string(content), "package main\nfunc main() {\n"), string(content))
	})

	t.Run("StartOutOfBounds", func(t *testing.T) {
		err := database.UpdateLine(t.Context(), filePath, 0, 3, "test")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out of bounds")
	})

	t.Run("EndOutOfBounds", func(t *testing.T) {
		err := database.UpdateLine(t.Context(), filePath, 3, 100, "test")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out of bounds")
	})

	t.Run("ReadError", func(t *testing.T) {
		err := database.UpdateLine(t.Context(), "non_existent.go", 1, 1, "test")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read file")
	})

	t.Run("Blacklisted", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)

		filePath := filepath.Join(tempDir, "Makefile")
		require.NoError(t, os.WriteFile(filePath, []byte("build:\n\techo hi\n"), 0644))

		err := database.UpdateLine(t.Context(), filePath, 1, 1, "build2:")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blacklisted")

		// File untouched.
		content, _ := os.ReadFile(filePath)
		assert.Contains(t, string(content), "build:")
	})
	deleteSetup := func(t *testing.T) (*DB, string) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "l.txt")
		require.NoError(t, os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0644))
		return database, path
	}

	t.Run("an empty replacement of one line removes just that line", func(t *testing.T) {
		database, path := deleteSetup(t)
		require.NoError(t, database.UpdateLine(t.Context(), path, 2, 2, ""))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "one\nthree\n", string(got))
	})
	t.Run("an empty replacement of the first line removes it", func(t *testing.T) {
		database, path := deleteSetup(t)
		require.NoError(t, database.UpdateLine(t.Context(), path, 1, 1, ""))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "two\nthree\n", string(got))
	})
	t.Run("a line beyond the file is an error", func(t *testing.T) {
		database, path := deleteSetup(t)
		assert.Error(t, database.UpdateLine(t.Context(), path, 99, 99, ""))
	})
	t.Run("line zero is an error", func(t *testing.T) {
		database, path := deleteSetup(t)
		assert.Error(t, database.UpdateLine(t.Context(), path, 0, 0, ""))
	})
	t.Run("a blacklisted file is refused", func(t *testing.T) {
		database, dir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)
		path := filepath.Join(dir, "Makefile")
		require.NoError(t, os.WriteFile(path, []byte("a\nb\n"), 0644))
		assert.ErrorContains(t, database.UpdateLine(t.Context(), path, 1, 1, ""), "blacklisted")
	})
	t.Run("a missing file is an error", func(t *testing.T) {
		database, dir := setupTestDB(t)
		assert.Error(t, database.UpdateLine(t.Context(), filepath.Join(dir, "none.txt"), 1, 1, ""))
	})
}

func TestDB_insertAfterLine(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	initialContent := "package main\nfunc main() {\n}"
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: initialContent}))

	t.Run("SuccessMiddle", func(t *testing.T) {
		err := database.insertAfterLine(t.Context(), filePath, 1, "// inserted")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		lines := strings.Split(string(content), "\n")
		require.GreaterOrEqual(t, len(lines), 2)
		assert.Equal(t, "// inserted", lines[1])
	})

	t.Run("SuccessTop", func(t *testing.T) {
		err := database.insertAfterLine(t.Context(), filePath, 0, "// top")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		lines := strings.Split(string(content), "\n")
		assert.Equal(t, "// top", lines[0])
	})

	t.Run("MultiLineText", func(t *testing.T) {
		filePath := filepath.Join(tempDir, "multi.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main"}))

		err := database.insertAfterLine(t.Context(), filePath, 1, "func a() {}\nfunc b() {}")
		require.NoError(t, err)

		content, _ := os.ReadFile(filePath)
		assert.Equal(t, "package main\nfunc a() {}\nfunc b() {}", string(content))
		require.NotNil(t, database.findNode("a"))
		require.NotNil(t, database.findNode("b"))
	})

	t.Run("OutOfBounds", func(t *testing.T) {
		err := database.insertAfterLine(t.Context(), filePath, 999, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out of bounds")
	})

	t.Run("NegativeOutOfBounds", func(t *testing.T) {
		err := database.insertAfterLine(t.Context(), filePath, -1, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out of bounds")
	})

	t.Run("ReadError", func(t *testing.T) {
		err := database.insertAfterLine(t.Context(), "non_existent.go", 0, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read file")
	})

}

func TestDB_DeleteFile(t *testing.T) {
	t.Run("deletes the file and records it", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"d/a.go": "package a\n\nfunc A() {}\n"})
		database := historyOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		require.NoError(t, database.DeleteFile(t.Context(), "d/a.go"))
		assert.True(t, missing(t, st, "d/a.go"))
		assert.Nil(t, database.findNode("A"))
		op, p := lastOp(t, database)
		assert.Equal(t, model.OpDelete, op)
		assert.Equal(t, "d/a.go", p)
	})
	t.Run("a folder is refused with the command that deletes one", func(t *testing.T) {
		database, _ := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "d/a.go", Content: "package a\n"}))
		assert.ErrorContains(t, database.DeleteFile(t.Context(), "d"), "delete folder d")
	})

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func target() {
		var delVar = 1
	}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)
	require.NotNil(t, database.findNode("target"))
	require.Len(t, database.ListVariable("delVar", "target"), 1)

	t.Run("Success", func(t *testing.T) {
		err := database.DeleteFile(t.Context(), filePath)
		require.NoError(t, err)

		assert.Nil(t, database.findNode("target"))
		assert.Len(t, database.ListVariable("delVar", "target"), 0)
		_, err = os.Stat(filePath)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("NotExistNoError", func(t *testing.T) {
		// Should not error if file doesn't exist
		err := database.DeleteFile(t.Context(), filepath.Join(tempDir, "does_not_exist.go"))
		require.NoError(t, err)
	})

	t.Run("Blacklisted", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)

		filePath := filepath.Join(tempDir, "Makefile")
		require.NoError(t, os.WriteFile(filePath, []byte("build:\n"), 0644))

		err := database.DeleteFile(t.Context(), filePath)
		require.Error(t, err)
		_, statErr := os.Stat(filePath)
		assert.NoError(t, statErr, "file should still exist")
	})
	// DeleteFile through the DB-level guard, not just the free function, to
	// prove the symlink check is actually wired into a real mutating path and
	// not only exercised directly.
	t.Run("RefusesSymlinkEscapingProjectRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		outside := t.TempDir()
		target := filepath.Join(outside, "secret.txt")
		require.NoError(t, os.WriteFile(target, []byte("secret"), 0644))

		link := filepath.Join(tempDir, "shared")
		linkDir(t, outside, link)

		err := database.DeleteFile(t.Context(), filepath.Join(link, "secret.txt"))
		require.Error(t, err)
		_, statErr := os.Stat(target)
		require.NoError(t, statErr, "the real target outside the project root must survive")
	})
	t.Run("RefusesOutsideProjectRoot", func(t *testing.T) {
		database, _ := setupTestDB(t)

		// A file genuinely outside the project, created directly (not through
		// the DB, which would itself refuse it).
		victim := filepath.Join("..", "victim.go")
		require.NoError(t, os.WriteFile(victim, []byte("package main\n"), 0644))

		err := database.DeleteFile(t.Context(), victim)
		require.ErrorIs(t, err, store.ErrBadPath)
		_, statErr := os.Stat(victim)
		require.NoError(t, statErr, "file outside the project root must survive")
	})
}

func TestDB_findNode(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func main() {}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)

	t.Run("Found", func(t *testing.T) {
		node := database.findNode("main")
		require.NotNil(t, node)
		assert.Equal(t, "main", node.Name)
	})

	t.Run("NotFound", func(t *testing.T) {
		node := database.findNode("missing")
		assert.Nil(t, node)
	})

}

func TestDB_filePaths(t *testing.T) {
	// FilePaths asks the filesystem, not the graph, and the difference is the
	// whole point: the index only holds files a grammar could parse, so a caller
	// constraining a read on it would refuse every README, Makefile and go.mod
	// in the project -- the files a person reaches for first.
	t.Run("SeesUnparseableFiles", func(t *testing.T) {
		root := t.TempDir()

		write := func(rel, content string) {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
		}

		writeGitignore(t, root, "secrets.env\n")
		write("src/app.go", "package src\n\nfunc App() {}\n")
		write("README.md", "# readme\n")
		write("Makefile", "build:\n\tgo build\n")
		write("secrets.env", "KEY=shh\n")
		write("node_modules/dep/index.js", "module.exports = {}\n")

		database := dbOn(t, folderStore(t, root))
		database.UseGitignore = true

		paths := map[string]bool{}
		for _, p := range database.filePaths(t.Context()) {
			paths[p] = true
		}

		for _, want := range []string{"src/app.go", "README.md", "Makefile"} {
			assert.True(t, paths[want], "FilePaths is missing %q -- a read of it would be refused", want)
		}
		assert.False(t, paths["secrets.env"], "a gitignored file must not be listed")
		for p := range paths {
			assert.False(t, strings.HasPrefix(p, "node_modules/"), "an ignored directory leaked into FilePaths: %q", p)
		}

		// And the narrow set really is narrower, or there would be no point to
		// having both.
		require.NoError(t, database.Index(t.Context(), ""))
		indexed := database.ListName(t.Context(), "indexed")
		for _, p := range indexed {
			assert.NotContains(t, []string{"README.md", "Makefile"}, p, "the indexed set should not contain the unparseable file")
		}
	})
	// A link to a regular file is skipped like every other link (FilePaths
	// only detects links, never follows them); the real file stays listed.
	t.Run("ALinkToAFileIsNotListed", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "real.go"), []byte("package main\n"), 0644))
		require.NoError(t, os.Symlink(filepath.Join(root, "real.go"), filepath.Join(root, "alias.go")))

		database := dbOn(t, folderStore(t, root))

		paths := database.filePaths(t.Context())
		assert.Contains(t, paths, "real.go")
		assert.NotContains(t, paths, "alias.go")
	})
	// A symlink named like a default-ignored directory (node_modules,
	// .git, ...) must be excluded the same way the real thing would be --
	// today's Lstat-based walk reports every symlink as "not a directory",
	// which used to skip the IgnoreSet.Skip check entirely regardless of what
	// the symlink actually pointed to.
	t.Run("SkipsSymlinkedDirectoryMatchingDefaultIgnoreList", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644))

		realModules := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(realModules, "pkg.js"), []byte("module.exports = {}"), 0644))
		linkDir(t, realModules, filepath.Join(root, "node_modules"))

		database := dbOn(t, folderStore(t, root))
		database.Ignore = NewIgnoreSet(true)
		require.NoError(t, database.parseFile(t.Context(), "main.go")) // establishes nothing, just avoids an empty DB

		paths := database.filePaths(t.Context())
		assert.Contains(t, paths, "main.go")
		assert.NotContains(t, paths, "node_modules", "a symlinked node_modules must not be listed as a file")
		for _, p := range paths {
			assert.NotContains(t, p, "pkg.js", "must never have walked through the symlink's target")
		}
	})
	// The same exclusion, but via a project's own .gitignore dirOnly rule
	// ("shared/") rather than the built-in default list -- a symlinked
	// directory must honour that rule exactly like a real one would.
	t.Run("SkipsSymlinkedDirectoryMatchingGitignoreDirOnlyRule", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("shared/\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644))

		outside := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(outside, "util.go"), []byte("package util\n"), 0644))
		linkDir(t, outside, filepath.Join(root, "shared"))

		database := dbOn(t, folderStore(t, root))
		database.UseGitignore = true

		paths := database.filePaths(t.Context())
		assert.Contains(t, paths, "main.go")
		assert.NotContains(t, paths, "shared", "a symlinked directory matching a dirOnly gitignore rule must be excluded")
	})
	// Baseline: even with no exclusion rule at all, a symlinked directory must
	// never show up in FilePaths as if it were a file -- FilePaths' whole
	// contract is "every file", and a directory (real or symlinked) is not one.
	t.Run("NeverListsASymlinkedDirectoryAsAFile", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644))

		outside := t.TempDir()
		linkDir(t, outside, filepath.Join(root, "elsewhere"))

		database := dbOn(t, folderStore(t, root))
		database.UseGitignore = false

		paths := database.filePaths(t.Context())
		assert.Contains(t, paths, "main.go")
		assert.NotContains(t, paths, "elsewhere")
	})
	// A link to a directory INSIDE the project is skipped like any other: the files
	// behind it are listed once, at their real path, and never again through the
	// alias -- listing them there would mean reading through the link.
	t.Run("ALinkInsideTheProjectIsNotWalkedTwice", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "real"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "real", "util.go"), []byte("package real\n"), 0644))
		linkDir(t, filepath.Join(root, "real"), filepath.Join(root, "alias"))

		database := dbOn(t, folderStore(t, root))

		paths := database.filePaths(t.Context())
		assert.Contains(t, paths, "real/util.go")
		for _, p := range paths {
			assert.NotContains(t, p, "alias", "a link is never walked, even one to a directory inside the project")
		}
	})
}

func TestDB_resolveNode(t *testing.T) {

	database, tempDir := setupTestDB(t)

	pkgA := filepath.Join(tempDir, "pkga", "a.go")
	pkgB := filepath.Join(tempDir, "pkgb", "b.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package pkga\nfunc Helper() {}"}))
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package pkgb\nfunc Helper() {}"}))
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "solo.go"), Content: "package main\nfunc Solo() {}"}))

	t.Run("UnambiguousBareName", func(t *testing.T) {
		node, err := database.resolveNode("Solo")
		require.NoError(t, err)
		assert.Equal(t, "Solo", node.Name)
	})

	t.Run("AmbiguousBareNameRefused", func(t *testing.T) {
		_, err := database.resolveNode("Helper")
		require.Error(t, err)

		var ambiguous *model.AmbiguousError
		require.ErrorAs(t, err, &ambiguous)
		assert.Equal(t, "Helper", ambiguous.Name)
		assert.ElementsMatch(t, []string{pkgA + ":Helper", pkgB + ":Helper"}, ambiguous.Locations)
	})

	t.Run("PathFormBypassesAmbiguity", func(t *testing.T) {
		node, err := database.resolveNode(pkgA + ":Helper")
		require.NoError(t, err)
		assert.Equal(t, pkgA, node.FilePath)

		node, err = database.resolveNode(pkgB + ":Helper")
		require.NoError(t, err)
		assert.Equal(t, pkgB, node.FilePath)
	})

	t.Run("NotFound", func(t *testing.T) {
		_, err := database.resolveNode("DoesNotExist")
		assert.ErrorIs(t, err, model.ErrNotFound)

		var ambiguous *model.AmbiguousError
		assert.False(t, errors.As(err, &ambiguous))
	})

	t.Run("TypeDotMethod", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		a := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: a, Content: "package main\n\ntype job struct{}\n\nfunc (j *job) snapshot() int { return 1 }\n"}))

		// The outline lists the method as job.snapshot: that spelling finds it.
		node, err := database.resolveNode("job.snapshot")
		require.NoError(t, err)
		assert.Equal(t, "snapshot", node.Name)
		assert.Equal(t, "job", node.Scope)

		// A type that has no such method does not.
		_, err = database.resolveNode("other.snapshot")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})

	t.Run("a path:Name that the file does not declare is not found", func(t *testing.T) {
		_, err := database.resolveNode(pkgA + ":Solo")
		assert.ErrorIs(t, err, model.ErrNotFound)
		_, err = database.resolveNode(filepath.Join(tempDir, "nope.go") + ":Solo")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})

	t.Run("two methods of one name in one file are ambiguous", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		a := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: a, Content: "package main\n\ntype Mem struct{}\n\ntype Half struct{}\n\nfunc (m Mem) Get() int { return 1 }\n\nfunc (h Half) Get() int { return 2 }\n"}))

		for _, ref := range []string{"Get", a + ":Get"} {
			_, err := database.resolveNode(ref)
			var ambiguous *model.AmbiguousError
			require.ErrorAs(t, err, &ambiguous, ref)
			assert.Equal(t, []string{a + ":Half.Get", a + ":Mem.Get"}, ambiguous.Locations)
		}
		node, err := database.resolveNode(a + ":Mem.Get")
		require.NoError(t, err)
		assert.Equal(t, "Mem", node.Scope)
	})
}

func TestNodeRefs(t *testing.T) {
	t.Run("one node per file is path:Name", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:F", "b.go:F"}, nodeRefs([]*model.Node{{Name: "F", FilePath: "b.go"}, {Name: "F", FilePath: "a.go"}}))
	})
	t.Run("several in one file are qualified by their receiver", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:Half.Get", "a.go:Mem.Get"}, nodeRefs([]*model.Node{{Name: "Get", Scope: "*Mem", FilePath: "a.go"}, {Name: "Get", Scope: "Half", FilePath: "a.go"}}))
	})
	t.Run("overloads of one ref count once", func(t *testing.T) {
		assert.Equal(t, []string{"A.java:A.f"}, nodeRefs([]*model.Node{{Name: "f", Scope: "A", FilePath: "A.java"}, {Name: "f", Scope: "A", FilePath: "A.java"}}))
	})
}

func TestDB_ListVariable(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func funcA() {
		var x = 1
	}
	func funcB() {
		var x = 2
	}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)

	t.Run("FoundScope", func(t *testing.T) {
		vars := database.ListVariable("x", "funcA")
		require.Len(t, vars, 1)
		assert.Equal(t, "funcA", vars[0].Scope)
	})

	t.Run("GlobalScope", func(t *testing.T) {
		vars := database.ListVariable("x", "")
		require.Len(t, vars, 2)
	})

	t.Run("NotFound", func(t *testing.T) {
		vars := database.ListVariable("missing", "")
		assert.Len(t, vars, 0)
	})

}

func TestDB_methodsOf(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func (m *MyStruct) MethodA() {}
	func (m *MyStruct) MethodB() {}
	func (other *Other) MethodC() {}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)

	t.Run("Found", func(t *testing.T) {
		methods := database.methodsOf("MyStruct")
		require.Len(t, methods, 2)
		assert.Equal(t, "MethodA", methods[0].Name)
		assert.Equal(t, "MethodB", methods[1].Name)
	})

	t.Run("NotFound", func(t *testing.T) {
		methods := database.methodsOf("MissingStruct")
		assert.Len(t, methods, 0)
	})

	t.Run("DoesNotDropMethodsFromASecondSameNamedStruct", func(t *testing.T) {
		// Two different Widget structs (different files) that both happen
		// to have a method called Render: a single-value db.Nodes map
		// would keep only one Render globally (name collision) and
		// silently lose the other struct's copy of it.
		pkgA := filepath.Join(tempDir, "pkga", "a.go")
		pkgB := filepath.Join(tempDir, "pkgb", "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package pkga\ntype Widget struct{}\nfunc (w *Widget) Render() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package pkgb\ntype Widget struct{}\nfunc (w *Widget) Render() {}"}))

		methods := database.methodsOf("Widget")
		require.Len(t, methods, 2)
		var files []string
		for _, m := range methods {
			files = append(files, m.FilePath)
		}
		assert.ElementsMatch(t, []string{pkgA, pkgB}, files)
	})

}

func TestDB_DeleteFolder(t *testing.T) {
	t.Run("deletes the folder and records every file", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"d/a.go": "package a\n\nfunc A() {}\n", "d/sub/b.txt": "b", "keep.go": "package k\n"})
		database := historyOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		require.NoError(t, database.DeleteFolder(t.Context(), "d"))
		assert.True(t, missing(t, st, "d"))
		assert.False(t, missing(t, st, "keep.go"))
		assert.Nil(t, database.findNode("A"))
		recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		assert.Len(t, recs, 2)
	})

	database, tempDir := setupTestDB(t)

	dirPath := filepath.Join(tempDir, "pkg1")
	file1 := filepath.Join(dirPath, "a.go")
	file2 := filepath.Join(dirPath, "b.go")

	err := database.CreateFile(t.Context(), &model.File{Path: file1, Content: "package main\nfunc funcA() {}"})
	require.NoError(t, err)
	err = database.CreateFile(t.Context(), &model.File{Path: file2, Content: "package main\nfunc funcB() {}"})
	require.NoError(t, err)

	require.NotNil(t, database.findNode("funcA"))
	require.NotNil(t, database.findNode("funcB"))

	t.Run("Success", func(t *testing.T) {
		err := database.DeleteFolder(t.Context(), dirPath)
		require.NoError(t, err)

		assert.Nil(t, database.findNode("funcA"))
		assert.Nil(t, database.findNode("funcB"))
		_, err = os.Stat(dirPath)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("RefusesWhenAnyFileBlacklisted", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)

		dirPath := filepath.Join(tempDir, "pkg1")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dirPath, "a.go"), Content: "package main\nfunc funcA() {}"}))
		require.NoError(t, os.WriteFile(filepath.Join(dirPath, "Makefile"), []byte("build:\n"), 0644))

		err := database.DeleteFolder(t.Context(), dirPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Makefile")

		_, statErr := os.Stat(dirPath)
		assert.NoError(t, statErr, "directory should be untouched")
	})
	t.Run("RefusesOutsideProjectRoot", func(t *testing.T) {
		database, _ := setupTestDB(t)

		outsideDir := filepath.Join("..", "outside")
		require.NoError(t, os.MkdirAll(outsideDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(outsideDir, "victim.go"), []byte("package main\n"), 0644))

		err := database.DeleteFolder(t.Context(), outsideDir)
		require.ErrorIs(t, err, store.ErrBadPath)
		_, statErr := os.Stat(outsideDir)
		require.NoError(t, statErr, "directory outside the project root must survive")
	})
	t.Run("a file that cannot be read for the history keeps the folder", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		folder := filepath.Join(dir, "locked")
		secret := filepath.Join(folder, "secret.txt")
		writeTestFile(t, secret, "keep me\n")
		require.NoError(t, os.Chmod(secret, 0o000))
		t.Cleanup(func() { _ = os.Chmod(secret, 0o644) })

		assert.ErrorContains(t, database.DeleteFolder(t.Context(), folder), "snapshot")
		assert.FileExists(t, secret, "nothing is removed that the history could not record")
	})
}

func TestDB_UpdateFile(t *testing.T) {
	t.Run("rewrites the file and records it", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"a.go": "package a\n\nfunc Old() {}\n"})
		database := historyOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\n\nfunc New() {}\n"}))
		assert.Equal(t, "package a\n\nfunc New() {}\n", readStore(t, st, "a.go"))
		assert.Nil(t, database.findNode("Old"))
		assert.NotNil(t, database.findNode("New"))
		op, _ := lastOp(t, database)
		assert.Equal(t, model.OpUpdate, op)
	})
	t.Run("WritesExactlyWhatWasGivenAndRefreshesTheGraph", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		path := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc Old() {}\n"}))

		// Deliberately not gofmt'd: an editor's save must not rewrite the text.
		edited := "package a\nfunc   New( ) {}\n"
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: path, Content: edited}))

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, edited, string(got))
		assert.Nil(t, database.findNode("Old"))
		assert.NotNil(t, database.findNode("New"))

		// A file no grammar reads is written too, with nothing to refresh.
		readme := filepath.Join(tempDir, "README.md")
		require.NoError(t, os.WriteFile(readme, []byte("# old\n"), 0o644))
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: readme, Content: "# new\n"}))
		got, _ = os.ReadFile(readme)
		assert.Equal(t, "# new\n", string(got))

		// It edits; it does not create.
		assert.Error(t, database.UpdateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "missing.go"), Content: "package x\n"}))
	})
	t.Run("a seal changes the seal, not the content", func(t *testing.T) {
		database, _ := sealedProject(t)
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "src/other.go", Seal: model.SealSealed}))
		assert.ErrorIs(t, database.UpdateFile(t.Context(), &model.File{Path: "src/other.go", Content: "package src\n"}), seal.ErrSealed)
		require.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "src/other.go", Seal: model.SealOpen}))
		assert.NoError(t, database.UpdateFile(t.Context(), &model.File{Path: "src/other.go", Content: "package src\n"}))
	})
	t.Run("content and a seal together are refused", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorContains(t, database.UpdateFile(t.Context(), &model.File{Path: "src/other.go", Content: "x", Seal: model.SealSealed}), "not both")
	})
	t.Run("a folder is refused with the command that seals one", func(t *testing.T) {
		database, _ := sealedProject(t)
		assert.ErrorContains(t, database.UpdateFile(t.Context(), &model.File{Path: "src", Seal: model.SealSealed}), "use: update folder src --seal")
	})
}

func TestDB_CreateLine(t *testing.T) {

	database, tempDir := setupTestDB(t)
	filePath := filepath.Join(tempDir, "ins.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("one\ntwo\nthree\n"), 0o644))

	read := func() string { b, _ := os.ReadFile(filePath); return string(b) }

	t.Run("AfterALine", func(t *testing.T) {
		require.NoError(t, database.CreateLine(t.Context(), filePath, 1, "1.5a\n1.5b"))
		assert.Equal(t, "one\n1.5a\n1.5b\ntwo\nthree\n", read())
	})
	t.Run("AtTheTop", func(t *testing.T) {
		require.NoError(t, database.CreateLine(t.Context(), filePath, 0, "zero"))
		assert.Equal(t, "zero\none\n1.5a\n1.5b\ntwo\nthree\n", read())
	})
	t.Run("AtTheEndKeepsTheFinalNewline", func(t *testing.T) {
		require.NoError(t, database.CreateLine(t.Context(), filePath, 6, "four"))
		assert.Equal(t, "zero\none\n1.5a\n1.5b\ntwo\nthree\nfour\n", read())
	})
	t.Run("OutOfBounds", func(t *testing.T) {
		err := database.CreateLine(t.Context(), filePath, 99, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out of bounds")
		assert.Error(t, database.CreateLine(t.Context(), filePath, -1, "x"))
	})
	t.Run("EmptyText", func(t *testing.T) {
		assert.Error(t, database.CreateLine(t.Context(), filePath, 1, ""))
	})
	t.Run("a trailing newline ends the last inserted line and adds no empty one", func(t *testing.T) {
		require.NoError(t, database.CreateLine(t.Context(), filePath, 0, "top\n"))
		require.NoError(t, database.CreateLine(t.Context(), filePath, 1, "second\n"))
		assert.Equal(t, "top\nsecond\nzero\none\n1.5a\n1.5b\ntwo\nthree\nfour\n", read())
	})
	t.Run("IntoAnEmptyFile", func(t *testing.T) {
		empty := filepath.Join(tempDir, "empty.txt")
		require.NoError(t, os.WriteFile(empty, nil, 0o644))
		require.NoError(t, database.CreateLine(t.Context(), empty, 0, "first"))
		b, _ := os.ReadFile(empty)
		assert.Equal(t, "first", string(b))
	})

}

const shapesSource = `package shapes

type Shape interface {
	Area() float64
	Name() string
}

type Square struct{}

func (s *Square) Area() float64 { return 1 }
func (s *Square) Name() string { return "sq" }

type Blob struct{}

func (b *Blob) Area() float64 { return 0 }

func Helper() {
	local := 1
	_ = local
}
`

func newShapesDB(t *testing.T) (*DB, string) {
	t.Helper()
	database, dir := setupTestDB(t)
	path := filepath.Join(dir, "shapes.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: shapesSource}))
	return database, path
}

func TestDB_nodesNamed(t *testing.T) {
	t.Run("ReturnsEveryNodeWithThatName", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "a", "a.go"), Content: "package a\nfunc Helper() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "b", "b.go"), Content: "package b\nfunc Helper() {}"}))
		assert.Len(t, database.nodesNamed("Helper"), 2)
	})
	t.Run("UnknownNameIsNil", func(t *testing.T) {
		database, _ := newShapesDB(t)
		assert.Nil(t, database.nodesNamed("Nope"))
	})
	t.Run("ColdDatabaseDecodesFromTheSavedIndex", func(t *testing.T) {
		database, path := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		nodes := cold.nodesNamed("Helper")
		require.Len(t, nodes, 1)
		assert.Equal(t, path, nodes[0].FilePath)
		assert.Contains(t, cold.nodes, "Helper", "the decoded nodes are cached")
	})
}

func TestDB_ListName(t *testing.T) {
	database, path := newShapesDB(t)

	t.Run("NoKindListsEveryNameSorted", func(t *testing.T) {
		names := database.ListName(t.Context(), "")
		assert.True(t, sort.StringsAreSorted(names))
		for _, want := range []string{"Shape", "Square", "Blob", "Helper", "local", "Area"} {
			assert.Contains(t, names, want)
		}
	})
	t.Run("KindFiltersCaseInsensitively", func(t *testing.T) {
		funcs := database.ListName(t.Context(), "func")
		assert.Contains(t, funcs, "Helper")
		assert.NotContains(t, funcs, "Square")
		assert.Equal(t, []string{"Blob", "Square"}, database.ListName(t.Context(), "type"))
		assert.Equal(t, []string{"Shape"}, database.ListName(t.Context(), "interface"))
	})
	t.Run("VariableKindIncludesTheVariableIndex", func(t *testing.T) {
		assert.Contains(t, database.ListName(t.Context(), "variable"), "local")
	})
	t.Run("IndexedListsParsedFilePaths", func(t *testing.T) {
		assert.Equal(t, []string{path}, database.ListName(t.Context(), "indexed"))
	})
	t.Run("FileListsTheFilesystem", func(t *testing.T) {
		assert.Equal(t, database.filePaths(t.Context()), database.ListName(t.Context(), "file"))
	})
	t.Run("DirListsAncestorsOfDescribableFiles", func(t *testing.T) {
		assert.Equal(t, func() []string {
			dirs := map[string]bool{}
			for _, f := range database.describableFiles(t.Context()) {
				addAncestorDirs(dirs, f)
			}
			out := []string{}
			for d := range dirs {
				out = append(out, d)
			}
			sort.Strings(out)
			return out
		}(), database.ListName(t.Context(), "dir"))
	})
	t.Run("UnknownKindIsEmpty", func(t *testing.T) {
		assert.Empty(t, database.ListName(t.Context(), "nonsense"))
	})
}

func TestSortedNames(t *testing.T) {
	t.Run("sorted, empty for nil", func(t *testing.T) {
		assert.Equal(t, []string{}, sortedNames(nil))
		assert.Equal(t, []string{"a", "b", "c"}, sortedNames(map[string]struct{}{"c": {}, "a": {}, "b": {}}))
	})
}

func TestDB_Locations(t *testing.T) {
	t.Run("one location per file, sorted", func(t *testing.T) {
		database, dir := setupTestDB(t)
		a, b := filepath.Join(dir, "a", "a.go"), filepath.Join(dir, "b", "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: b, Content: "package b\nfunc Helper() {}\nfunc Twice() {}\nfunc Twice2() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: a, Content: "package a\nfunc Helper() {}"}))

		assert.Equal(t, []string{a, b}, database.Locations("Helper"), "sorted and one per file")
		assert.Equal(t, []string{b}, database.Locations("Twice"))
		assert.Empty(t, database.Locations("Missing"))
	})
}

func TestDistinctFilePaths(t *testing.T) {
	t.Run("sorted and without duplicates", func(t *testing.T) {
		n := func(p string) *model.Node { return &model.Node{FilePath: p} }
		assert.Nil(t, distinctFilePaths(nil))
		assert.Equal(t, []string{"a", "b"}, distinctFilePaths([]*model.Node{n("b"), n("a"), n("b"), n("a")}))
	})
}

func TestNodeLineRange(t *testing.T) {
	tests := []struct {
		name       string
		node       model.Node
		start, end int
	}{
		{"PlainNode", model.Node{Line: 5, EndLine: 9}, 5, 9},
		{"DocCommentExtendsTheStart", model.Node{Line: 5, EndLine: 9, CommentStartLine: 3}, 3, 9},
		{"CommentAfterTheNodeIsIgnored", model.Node{Line: 5, EndLine: 9, CommentStartLine: 7}, 5, 9},
		{"EndBeforeStartIsClamped", model.Node{Line: 5, EndLine: 2}, 5, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end := nodeLineRange(&tt.node)
			assert.Equal(t, tt.start, start)
			assert.Equal(t, tt.end, end)
		})
	}
}

func TestDB_Source(t *testing.T) {
	database, path := newShapesDB(t)

	t.Run("ReturnsTheNodeText", func(t *testing.T) {
		node := database.findNode("Helper")
		require.NotNil(t, node)
		src, err := database.Source(t.Context(), node)
		require.NoError(t, err)
		assert.Equal(t, "func Helper() {\n\tlocal := 1\n\t_ = local\n}", src)
	})
	t.Run("MissingFileIsAnError", func(t *testing.T) {
		_, err := database.Source(t.Context(), &model.Node{FilePath: filepath.Join(filepath.Dir(path), "gone.go"), Line: 1, EndLine: 1})
		assert.ErrorContains(t, err, "failed to read file")
	})
	t.Run("RangeBeyondTheFileIsAnError", func(t *testing.T) {
		_, err := database.Source(t.Context(), &model.Node{FilePath: path, Line: 1, EndLine: 9999})
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("LineZeroIsAnError", func(t *testing.T) {
		_, err := database.Source(t.Context(), &model.Node{FilePath: path, Line: 0, EndLine: 0})
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("of a resolved declaration", func(t *testing.T) {

		database, tempDir := setupTestDB(t)

		filePath := filepath.Join(tempDir, "test.go")
		content := "package main\n\n// MyDoc\nfunc main() {\n\tvar a = 1\n}"
		err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
		require.NoError(t, err)

		t.Run("Success", func(t *testing.T) {
			node, err := database.resolveNode("main")
			require.NoError(t, err)
			code, err := database.Source(t.Context(), node)
			require.NoError(t, err)
			assert.Contains(t, code, "// MyDoc")
			assert.Contains(t, code, "func main() {")
			assert.Contains(t, code, "var a = 1")
			assert.Contains(t, code, "}")
		})

		t.Run("NotFound", func(t *testing.T) {
			_, err := database.Source(t.Context(), &model.Node{FilePath: filepath.Join(tempDir, "missing.go"), Line: 1, EndLine: 1})
			require.Error(t, err)
		})

		t.Run("AmbiguousRefusedThenResolvedByPath", func(t *testing.T) {
			pkgA := filepath.Join(tempDir, "pkga", "a.go")
			pkgB := filepath.Join(tempDir, "pkgb", "b.go")
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package pkga\nfunc Dup() { println(\"a\") }"}))
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package pkgb\nfunc Dup() { println(\"b\") }"}))

			node, err := database.resolveNode(pkgA + ":Dup")
			require.NoError(t, err)
			code, err := database.Source(t.Context(), node)
			require.NoError(t, err)
			assert.Contains(t, code, `println("a")`)
		})
	})
}

func TestDB_methodsNamed(t *testing.T) {
	database, _ := newShapesDB(t)

	t.Run("TypeDotMethod", func(t *testing.T) {
		nodes := database.methodsNamed("Square.Area")
		require.Len(t, nodes, 1)
		assert.Equal(t, "Area", nodes[0].Name)
	})
	t.Run("PointerReceiverIsIgnored", func(t *testing.T) {
		assert.Len(t, database.methodsNamed("Blob.Area"), 1)
	})
	t.Run("WrongTypeFindsNothing", func(t *testing.T) {
		assert.Empty(t, database.methodsNamed("Blob.Name"))
	})
	t.Run("RefsWithoutTheShapeFindNothing", func(t *testing.T) {
		for _, ref := range []string{"Area", ".Area", "Square.", ""} {
			assert.Empty(t, database.methodsNamed(ref), ref)
		}
	})
}

func TestDB_interfaceMethods(t *testing.T) {
	database, _ := newShapesDB(t)

	t.Run("ListsDeclaredMethods", func(t *testing.T) {
		methods, ok := database.interfaceMethods("Shape")
		require.True(t, ok)
		assert.ElementsMatch(t, []string{"Area", "Name"}, methods)
	})
	t.Run("NonInterfaceIsNotFound", func(t *testing.T) {
		methods, ok := database.interfaceMethods("Square")
		assert.False(t, ok)
		assert.Nil(t, methods)
	})
	t.Run("UnknownNameIsNotFound", func(t *testing.T) {
		_, ok := database.interfaceMethods("Nope")
		assert.False(t, ok)
	})
}

func TestDB_implements(t *testing.T) {
	database, _ := newShapesDB(t)

	t.Run("FullImplementationMissesNothing", func(t *testing.T) {
		missing, ok := database.implements("Square", "Shape")
		assert.True(t, ok)
		assert.Empty(t, missing)
	})
	t.Run("PartialImplementationListsTheMissingMethods", func(t *testing.T) {
		missing, ok := database.implements("Blob", "Shape")
		assert.True(t, ok)
		assert.Equal(t, []string{"Name"}, missing)
	})
	t.Run("UnknownInterface", func(t *testing.T) {
		missing, ok := database.implements("Square", "Nope")
		assert.False(t, ok)
		assert.Nil(t, missing)
	})
	t.Run("ValueReceiverMethodsCount", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src := "package v\n\ntype I interface {\n\tM()\n}\n\ntype T struct{}\n\nfunc (t T) M() {}\n"
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "v.go"), Content: src}))
		missing, ok := database.implements("T", "I")
		assert.True(t, ok)
		assert.Empty(t, missing)
	})
	t.Run("UnknownTypeMissesEverything", func(t *testing.T) {
		missing, ok := database.implements("Ghost", "Shape")
		assert.True(t, ok)
		assert.ElementsMatch(t, []string{"Area", "Name"}, missing)
	})
}

func TestDB_typesImplementing(t *testing.T) {
	database, _ := newShapesDB(t)

	t.Run("ListsOnlyTheFulfillingTypes", func(t *testing.T) {
		names, ok := database.typesImplementing("Shape")
		assert.True(t, ok)
		assert.Equal(t, []string{"Square"}, names)
	})
	t.Run("UnknownInterface", func(t *testing.T) {
		names, ok := database.typesImplementing("Nope")
		assert.False(t, ok)
		assert.Nil(t, names)
	})
}

func TestDB_ListMethod(t *testing.T) {
	database, tempDir := setupTestDB(t)
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "a.go"), Content: "package a\ntype W struct{}\nfunc (w *W) Render() {}"}))

	t.Run("lists the methods and the file of the type", func(t *testing.T) {
		list := database.ListMethod("W")
		require.Len(t, list.Methods, 1)
		assert.Equal(t, "Render", list.Methods[0].Name)
		assert.Equal(t, []string{filepath.Join(tempDir, "a.go")}, list.Locations)
	})
	t.Run("a type declared in two files has both locations", func(t *testing.T) {
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "b.go"), Content: "package b\ntype W struct{}\nfunc (w *W) Render() {}"}))
		list := database.ListMethod("W")
		assert.Len(t, list.Methods, 2)
		assert.Len(t, list.Locations, 2)
	})
}

func TestDB_GetImplementation(t *testing.T) {
	database, _ := newShapesDB(t)

	t.Run("without a type lists the fulfilling types", func(t *testing.T) {
		impl, err := database.GetImplementation("Shape", "")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"Area", "Name"}, impl.Methods)
		assert.Equal(t, []string{"Square"}, impl.Types)
		assert.Len(t, impl.Locations, 1)
	})
	t.Run("with a type lists what it misses", func(t *testing.T) {
		impl, err := database.GetImplementation("Shape", "Blob")
		require.NoError(t, err)
		assert.Equal(t, []string{"Name"}, impl.Missing)
		assert.Empty(t, impl.Types)
	})
	t.Run("a fulfilling type misses nothing", func(t *testing.T) {
		impl, err := database.GetImplementation("Shape", "Square")
		require.NoError(t, err)
		assert.Empty(t, impl.Missing)
	})
	t.Run("a name that is no interface is an error", func(t *testing.T) {
		_, err := database.GetImplementation("Square", "")
		assert.ErrorContains(t, err, "is not a known interface")
	})
}

func TestDB_cleanVarIndex(t *testing.T) {
	newVar := func(file, scope string) *model.Node {
		return &model.Node{Type: "variable", Name: "x", FilePath: file, Scope: scope}
	}
	t.Run("DropsOnlyTheMatchingEntry", func(t *testing.T) {
		database := &DB{varIndex: map[string][]*model.Node{"x": {newVar("a.go", "F"), newVar("a.go", "G"), newVar("b.go", "F")}}}
		database.cleanVarIndex("x", "a.go", "F")
		require.Len(t, database.varIndex["x"], 2)
		assert.Equal(t, "G", database.varIndex["x"][0].Scope)
		assert.Equal(t, "b.go", database.varIndex["x"][1].FilePath)
	})
	t.Run("RemovesTheKeyWhenNothingIsLeft", func(t *testing.T) {
		database := &DB{varIndex: map[string][]*model.Node{"x": {newVar("a.go", "F")}}}
		database.cleanVarIndex("x", "a.go", "F")
		assert.NotContains(t, database.varIndex, "x")
	})
	t.Run("UnknownVariableIsHarmless", func(t *testing.T) {
		database := &DB{varIndex: map[string][]*model.Node{"y": {newVar("a.go", "F")}}}
		database.cleanVarIndex("x", "a.go", "F")
		assert.Len(t, database.varIndex, 1)
	})
}

func TestDB_updateLines(t *testing.T) {
	t.Run("replaces the range and records the given note", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		path := filepath.Join(dir, "a.txt")
		writeTestFile(t, path, "one\ntwo\nthree\n")
		require.NoError(t, database.updateLines(t.Context(), path, 2, 2, "TWO", "my note"))
		assert.Equal(t, "one\nTWO\nthree\n", readFile(t, path))
		recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: path})
		require.NoError(t, err)
		require.NotEmpty(t, recs)
		assert.Equal(t, "my note", recs[len(recs)-1].Note)
	})
	t.Run("empty text deletes the range", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		path := filepath.Join(dir, "a.txt")
		writeTestFile(t, path, "one\ntwo\nthree\n")
		require.NoError(t, database.updateLines(t.Context(), path, 1, 2, "", "delete"))
		assert.Equal(t, "three\n", readFile(t, path))
	})
	t.Run("a range outside the file is refused and changes nothing", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		path := filepath.Join(dir, "a.txt")
		writeTestFile(t, path, "one\n")
		assert.ErrorContains(t, database.updateLines(t.Context(), path, 0, 1, "x", ""), "startLine 0 out of bounds")
		assert.ErrorContains(t, database.updateLines(t.Context(), path, 2, 1, "x", ""), "endLine 1 out of bounds")
		assert.ErrorContains(t, database.updateLines(t.Context(), path, 1, 9, "x", ""), "endLine 9 out of bounds")
		assert.Equal(t, "one\n", readFile(t, path))
	})
}

func TestDB_allNames(t *testing.T) {
	t.Run("every name of the graph, sorted, without the empty one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "a.go"), Content: "package a\n\nfunc Zed() {\n\tlocal := 1\n\t_ = local\n}\n\nfunc Abe() {}\n"}))
		names := database.allNames()
		assert.Contains(t, names, "Abe")
		assert.Contains(t, names, "Zed")
		assert.NotContains(t, names, "")
		assert.IsNonDecreasing(t, names)
	})
	t.Run("an empty database has none", func(t *testing.T) {
		database, _ := setupTestDB(t)
		assert.Empty(t, database.allNames())
	})
}
