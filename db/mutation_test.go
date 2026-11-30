package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_DeleteFunction(t *testing.T) {

	database, tempDir := setupTestDB(t)

	t.Run("Success", func(t *testing.T) {
		path := filepath.Join(tempDir, "d.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package main\nfunc DelMe() {\n\tprintln(1)\n}\nfunc keep() {}"}))

		_, err := database.DeleteFunction(t.Context(), "DelMe")

		require.NoError(t, err)

		content, _ := os.ReadFile(path)
		assert.NotContains(t, string(content), "DelMe")
		assert.Contains(t, string(content), "func keep")
	})

	t.Run("AmbiguousRefusedThenResolvedByPath", func(t *testing.T) {
		pkgA := filepath.Join(tempDir, "delpkga", "a.go")
		pkgB := filepath.Join(tempDir, "delpkgb", "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package delpkga\nfunc Dup() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package delpkgb\nfunc Dup() {}"}))

		_, err := database.DeleteFunction(t.Context(), "Dup")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ambiguous")

		// Both untouched by the refused bare-name attempt.
		aContent, _ := os.ReadFile(pkgA)
		assert.Contains(t, string(aContent), "func Dup")
		bContent, _ := os.ReadFile(pkgB)
		assert.Contains(t, string(bContent), "func Dup")

		_, err = database.DeleteFunction(t.Context(), pkgA+":Dup")

		require.NoError(t, err)
		aContent, _ = os.ReadFile(pkgA)
		assert.NotContains(t, string(aContent), "func Dup")
		bContent, _ = os.ReadFile(pkgB)
		assert.Contains(t, string(bContent), "func Dup") // untouched
	})

	t.Run("a type is refused with the command that deletes one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.DeleteFunction(t.Context(), "Box")
		assert.ErrorContains(t, err, "use: delete type Box")
		assert.Contains(t, readFile(t, filepath.Join(dir, "p.go")), "type Box", "nothing was deleted")
	})
}

func TestDB_UpdateFunction(t *testing.T) {

	database, tempDir := setupTestDB(t)

	t.Run("Success", func(t *testing.T) {
		path := filepath.Join(tempDir, "u.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package main\nfunc UpdMe() {\n\tprintln(1)\n}"}))

		_, err := database.UpdateFunction(t.Context(), "UpdMe", "func UpdMe() {\n\tprintln(2)\n}")

		require.NoError(t, err)

		content, _ := os.ReadFile(path)
		assert.Contains(t, string(content), "println(2)")
	})

	t.Run("AmbiguousRefusedThenResolvedByPath", func(t *testing.T) {
		pkgA := filepath.Join(tempDir, "updpkga", "a.go")
		pkgB := filepath.Join(tempDir, "updpkgb", "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package updpkga\nfunc Dup() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package updpkgb\nfunc Dup() {}"}))

		_, err := database.UpdateFunction(t.Context(), "Dup", "func Dup() { /* changed */ }")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ambiguous")

		_, err = database.UpdateFunction(t.Context(), pkgA+":Dup", "func Dup() { /* changed */ }")

		require.NoError(t, err)
		aContent, _ := os.ReadFile(pkgA)
		assert.Contains(t, string(aContent), "changed")
		bContent, _ := os.ReadFile(pkgB)
		assert.NotContains(t, string(bContent), "changed")
	})

	// The replacement body is written as the model supplied it: no formatting.
	t.Run("WritesReplacementAsGiven", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "test.go")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\n\nfunc greet() {\n\tprintln(\"hi\")\n}\n"}))

		_, err := database.UpdateFunction(t.Context(), "greet", "func greet() {\n println(\"bye\")\n}")

		require.NoError(t, err)

		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Contains(t, string(content), " println(\"bye\")", "the replacement is written as given")
	})
	t.Run("a type is refused with the command that updates one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.UpdateFunction(t.Context(), "Box", "func Box() {}")
		assert.ErrorContains(t, err, "use: update type Box")
	})
	t.Run("returns the declaration as it was", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		node, err := database.UpdateFunction(t.Context(), "Second", "func Second() { println() }")
		require.NoError(t, err)
		assert.Equal(t, "Second", node.Name)
		assert.Equal(t, filepath.Join(dir, "p.go"), node.FilePath)
	})
}

func TestDB_MoveFunction(t *testing.T) {
	t.Run("CrossFile", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		src := filepath.Join(tempDir, "a.go")
		dst := filepath.Join(tempDir, "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\n\n// Helper docs\nfunc Helper() {\n\tprintln(1)\n}\n\nfunc main() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package main\n\nfunc other() {}"}))

		moved, err := database.MoveFunction(t.Context(), "Helper", dst, 2)
		require.NoError(t, err)
		assert.Equal(t, dst, moved.FilePath, "the declaration at its new place")
		assert.Equal(t, 3, moved.CommentStartLine)
		assert.Equal(t, 4, moved.Line)

		srcContent, _ := os.ReadFile(src)
		assert.NotContains(t, string(srcContent), "func Helper")
		assert.Contains(t, string(srcContent), "func main")

		dstContent, _ := os.ReadFile(dst)
		assert.Contains(t, string(dstContent), "// Helper docs\nfunc Helper() {\n\tprintln(1)\n}")

		node := database.findNode("Helper")
		require.NotNil(t, node)
		assert.Equal(t, dst, node.FilePath)
	})
	t.Run("SameFileReposition", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		path := filepath.Join(tempDir, "s.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package main\n\nfunc first() {\n\tprintln(1)\n}\n\nfunc second() {\n\tprintln(2)\n}"}))

		// Move first() to below second(), i.e. past its own original range --
		// exercises the afterLine shift-adjustment for lines below the deleted block.
		_, err := database.MoveFunction(t.Context(), "first", path, 9)
		require.NoError(t, err)

		content, _ := os.ReadFile(path)
		lines := strings.Split(string(content), "\n")
		firstIdx, secondIdx := -1, -1
		for i, l := range lines {
			if strings.Contains(l, "func first") {
				firstIdx = i
			}
			if strings.Contains(l, "func second") {
				secondIdx = i
			}
		}
		require.NotEqual(t, -1, firstIdx)
		require.NotEqual(t, -1, secondIdx)
		assert.Greater(t, firstIdx, secondIdx, "first() should now appear after second()")
	})
	t.Run("DestLineInsideOwnRange", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		path := filepath.Join(tempDir, "s.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package main\n\nfunc first() {\n\tprintln(1)\n}"}))

		_, err := database.MoveFunction(t.Context(), "first", path, 4)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "own range")
	})
	t.Run("DestFileMissing", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		src := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc first() {}"}))

		_, err := database.MoveFunction(t.Context(), "first", filepath.Join(tempDir, "missing.go"), 0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		// Nothing should have been mutated in srcFile.
		content, _ := os.ReadFile(src)
		assert.Contains(t, string(content), "func first")
	})
	t.Run("NotFound", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		dst := filepath.Join(tempDir, "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package main"}))

		_, err := database.MoveFunction(t.Context(), "doesNotExist", dst, 0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
	t.Run("AmbiguousNameRefused", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		pkgA := filepath.Join(tempDir, "pkga", "a.go")
		pkgB := filepath.Join(tempDir, "pkgb", "b.go")
		dst := filepath.Join(tempDir, "dest.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package pkga\n\nfunc Helper() {\n\tprintln(\"a\")\n}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package pkgb\n\nfunc Helper() {\n\tprintln(\"b\")\n}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package main"}))

		_, err := database.MoveFunction(t.Context(), "Helper", dst, 1)
		var ambiguous *model.AmbiguousError
		require.ErrorAs(t, err, &ambiguous)
		assert.Len(t, ambiguous.Locations, 2)

		// Neither source file, nor the destination, should have been touched.
		aContent, _ := os.ReadFile(pkgA)
		assert.Contains(t, string(aContent), "func Helper")
		bContent, _ := os.ReadFile(pkgB)
		assert.Contains(t, string(bContent), "func Helper")
		dstContent, _ := os.ReadFile(dst)
		assert.Equal(t, "package main", string(dstContent))
	})
	t.Run("UniqueNameAcrossSiblingPackagesStillWorks", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		pkgA := filepath.Join(tempDir, "pkga", "a.go")
		pkgB := filepath.Join(tempDir, "pkgb", "b.go")
		dst := filepath.Join(tempDir, "dest.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgA, Content: "package pkga\n\nfunc OnlyHere() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: pkgB, Content: "package pkgb\n\nfunc SomethingElse() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package main"}))

		_, err := database.MoveFunction(t.Context(), "OnlyHere", dst, 1)
		require.NoError(t, err)

		dstContent, _ := os.ReadFile(dst)
		assert.Contains(t, string(dstContent), "func OnlyHere")
	})
	t.Run("RecordsHistoryOnBothFiles", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		src := filepath.Join(tempDir, "a.go")
		dst := filepath.Join(tempDir, "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc histMoveNode() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package main"}))

		_, err := database.MoveFunction(t.Context(), "histMoveNode", dst, 0)
		require.NoError(t, err)

		srcRecords, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: src})
		require.NoError(t, err)
		require.NotEmpty(t, srcRecords)
		assert.Equal(t, "update", string(srcRecords[len(srcRecords)-1].Op))

		dstRecords, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: dst})
		require.NoError(t, err)
		require.NotEmpty(t, dstRecords)
		assert.Equal(t, "update", string(dstRecords[len(dstRecords)-1].Op))
		assert.Contains(t, dstRecords[len(dstRecords)-1].NewContent, "func histMoveNode")
	})
	t.Run("RefusesWhenDestFileOutsideProjectRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		src := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\n\nfunc Helper() {\n\tprintln(1)\n}\n\nfunc main() {}"}))

		outsideDir := t.TempDir()
		destFile := filepath.Join(outsideDir, "b.go")
		require.NoError(t, os.WriteFile(destFile, []byte("package main\n"), 0644))

		_, err := database.MoveFunction(t.Context(), "Helper", destFile, 0)
		require.Error(t, err)

		content, _ := os.ReadFile(src)
		assert.Contains(t, string(content), "func Helper", "the node must not have been removed from its source file")
	})
	t.Run("a type is refused with the command that moves one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.MoveFunction(t.Context(), "Box", path, 0)
		assert.ErrorContains(t, err, "use: move type Box")
	})
}

func TestDB_Replace(t *testing.T) {
	t.Run("SkipsBlacklistedFiles", func(t *testing.T) {
		// Search/Replace only ever sees indexed (parsed) files, so exercising the
		// skip path needs a blacklist pattern matching one of those -- Makefile
		// and *.sh never get parsed (no grammar), so they'd never reach Replace's
		// candidate list regardless of the blacklist.
		database, tempDir := setupTestDB(t)

		// Create both files before the blacklist is attached -- CreateFile is
		// itself guarded, so setting it up first would block b.go's own creation.
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "a.go"), Content: "package main\nfunc funcA() { println(\"found\") }"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(tempDir, "b.go"), Content: "package main\nfunc funcB() { println(\"found\") }"}))

		bl, err := parseBlacklist(`b\.go$` + "\n")
		require.NoError(t, err)
		database.Blacklist = bl

		count, skipped, err := database.Replace(t.Context(), "found", "found", ReplaceOptions{All: true})
		require.NoError(t, err)
		assert.Equal(t, 2, count) // both matches found by Search, before the per-file skip
		require.Len(t, skipped, 1)
		assert.Contains(t, skipped[0], "b.go")

		aContent, _ := os.ReadFile(filepath.Join(tempDir, "a.go"))
		assert.Contains(t, string(aContent), "found")

		bContent, _ := os.ReadFile(filepath.Join(tempDir, "b.go"))
		assert.Contains(t, string(bContent), "found", "b.go should be untouched")
	})
	t.Run("without All the one place inside a declaration is refused and nothing changes", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nfunc Only() {\n\tprintln(\"unique text\")\n}\n"}))
		_, _, err := database.Replace(t.Context(), "unique text", "other", ReplaceOptions{})
		assert.ErrorContains(t, err, "update function Only")
		assert.Contains(t, readFile(t, path), "unique text")
	})
	t.Run("text that matches nothing is an error naming the closest lines", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "a.go"), Content: "package a\n\nfunc HandleRequest() {}\n"}))
		_, _, err := database.Replace(t.Context(), "handlerequest()", "x", ReplaceOptions{All: true})
		assert.ErrorContains(t, err, "nothing was changed")
		assert.ErrorContains(t, err, "func HandleRequest() {}")
	})
}

func TestDB_MoveFile(t *testing.T) {
	t.Run("moves the file and records it", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"a/x.go": "package a\n\nfunc X() {}\n"})
		database := historyOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		_, err := database.MoveFile(t.Context(), "a/x.go", "b/y.go", model.MoveOptions{})
		require.NoError(t, err)
		assert.True(t, missing(t, st, "a/x.go"))
		assert.Equal(t, "package a\n\nfunc X() {}\n", readStore(t, st, "b/y.go"))
		assert.Equal(t, "b/y.go", database.findNode("X").FilePath)
		op, p := lastOp(t, database)
		assert.Equal(t, model.OpMove, op)
		assert.Equal(t, "a/x.go", p)
	})
	t.Run("RefusesWhenBlacklisted", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)

		src := filepath.Join(tempDir, "Makefile")
		require.NoError(t, os.WriteFile(src, []byte("build:\n"), 0644))
		dst := filepath.Join(tempDir, "Makefile.bak")

		_, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
		require.Error(t, err)
		_, statErr := os.Stat(src)
		assert.NoError(t, statErr, "source should be untouched")
	})
	t.Run("File", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		src := filepath.Join(tempDir, "old.go")
		dst := filepath.Join(tempDir, "new.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc movedFunc() {}"}))

		changed, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
		require.NoError(t, err)
		assert.Empty(t, changed)

		_, statErr := os.Stat(src)
		assert.True(t, os.IsNotExist(statErr))
		_, statErr = os.Stat(dst)
		assert.NoError(t, statErr)

		node := database.findNode("movedFunc")
		require.NotNil(t, node)
		assert.Equal(t, dst, node.FilePath)
	})
	t.Run("File_UpdatesReferences", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		src := filepath.Join(tempDir, "utils", "helper.go")
		dst := filepath.Join(tempDir, "utils", "helper2.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package utils\nfunc Helper() {}"}))

		relSrc, err := filepath.Rel(tempDir, src)
		require.NoError(t, err)
		callerPath := filepath.Join(tempDir, "main.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: callerPath, Content: "package main\n// see " + filepath.ToSlash(relSrc) + "\nfunc main() {}"}))

		relDst, err := filepath.Rel(tempDir, dst)
		require.NoError(t, err)

		// Move() itself operates on absolute-ish paths as given; exercise the
		// underlying reference rewrite the same way UpdateReferences is tested,
		// via the relative forms actually present in the caller file.
		changed, err := database.cleaner.UpdateReferences(t.Context(), database, relSrc, relDst)
		require.NoError(t, err)
		require.Len(t, changed, 1)

		content, err := os.ReadFile(callerPath)
		require.NoError(t, err)
		assert.Contains(t, string(content), filepath.ToSlash(relDst)) // references are written with forward slashes

		_, moveErr := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
		require.NoError(t, moveErr)
	})
	t.Run("RefusesWhenSourceOutsideProjectRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		outsideDir := t.TempDir()
		src := filepath.Join(outsideDir, "victim.go")
		require.NoError(t, os.WriteFile(src, []byte("package main\n"), 0644))
		dst := filepath.Join(tempDir, "stolen.go")

		_, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
		require.Error(t, err)
		_, statErr := os.Stat(dst)
		assert.True(t, os.IsNotExist(statErr), "nothing should have landed inside the project root")
	})
	t.Run("RefusesWhenDestinationOutsideProjectRoot", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		src := filepath.Join(tempDir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package main\nfunc main() {}"}))
		dst := filepath.Join("..", "exfiltrated.go")

		_, err := database.MoveFile(t.Context(), src, dst, model.MoveOptions{})
		require.Error(t, err)
		_, statErr := os.Stat(src)
		require.NoError(t, statErr, "source must be untouched when the destination is refused")
	})
	t.Run("a folder is refused with the command that moves one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		writeTestFile(t, filepath.Join(dir, "pkg", "a.go"), "package pkg\n")
		_, err := database.MoveFile(t.Context(), filepath.Join(dir, "pkg"), filepath.Join(dir, "lib"), model.MoveOptions{})
		assert.ErrorContains(t, err, "is a folder -- use: move folder")
		assert.DirExists(t, filepath.Join(dir, "pkg"))
	})
}

func TestDB_replaceTargets(t *testing.T) {
	setup := func(t *testing.T) (*DB, string) {
		database, dir := setupTestDB(t)
		for name, src := range map[string]string{
			"b.go": "package p\n\nfunc B() { target() }\n",
			"a.go": "package p\n\nfunc A() { target() }\n",
			"c.go": "package p\n\nfunc C() {}\n",
		} {
			require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, name), Content: src}))
		}
		return database, dir
	}

	t.Run("ListsMatchingFilesSortedAndOnce", func(t *testing.T) {
		database, dir := setup(t)
		assert.Equal(t, []string{filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")}, database.replaceTargets(t.Context(), "target"))
	})
	t.Run("NothingMatchingIsEmpty", func(t *testing.T) {
		database, _ := setup(t)
		assert.Empty(t, database.replaceTargets(t.Context(), "zzz_not_there"))
	})
	t.Run("BlacklistedFilesAreLeftOut", func(t *testing.T) {
		database, dir := setup(t)
		bl, err := parseBlacklist(`b\.go$` + "\n")
		require.NoError(t, err)
		database.Blacklist = bl
		assert.Equal(t, []string{filepath.Join(dir, "a.go")}, database.replaceTargets(t.Context(), "target"))
	})
	t.Run("ChangesNothing", func(t *testing.T) {
		database, dir := setup(t)
		before, err := os.ReadFile(filepath.Join(dir, "a.go"))
		require.NoError(t, err)
		database.replaceTargets(t.Context(), "target")
		after, err := os.ReadFile(filepath.Join(dir, "a.go"))
		require.NoError(t, err)
		assert.Equal(t, before, after)
	})
}

func TestDB_moveFile(t *testing.T) {
	t.Run("RenamesAndReindexes", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := filepath.Join(dir, "old.go"), filepath.Join(dir, "new.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package p\n\nfunc Mover() {}\n"}))

		refs, err := database.moveFile(t.Context(), src, dst, false)
		require.NoError(t, err)
		assert.Empty(t, refs)
		assert.NoFileExists(t, src)
		assert.FileExists(t, dst)
		node := database.findNode("Mover")
		require.NotNil(t, node)
		assert.Equal(t, dst, node.FilePath)
	})
	t.Run("RecordsAMoveInHistory", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		src, dst := filepath.Join(dir, "old.go"), filepath.Join(dir, "new.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package p\n\nfunc Mover() {}\n"}))

		_, err := database.moveFile(t.Context(), src, dst, false)
		require.NoError(t, err)
		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: dst})
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, model.OpMove, records[0].Op)
		assert.Equal(t, src, records[0].Path)
		assert.Equal(t, records[0].OldContent, records[0].NewContent, "a move does not change the bytes")
	})
	t.Run("UpdateRefsRewritesOtherFiles", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := filepath.Join(dir, "utils", "old.go"), filepath.Join(dir, "utils", "new.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package utils\n\nfunc Mover() {}\n"}))
		other := filepath.Join(dir, "main.go")
		oldRef := filepath.ToSlash(src)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: other, Content: "package main\n\n// see " + oldRef + "\nfunc main() {}\n"}))

		refs, err := database.moveFile(t.Context(), src, dst, true)
		require.NoError(t, err)
		assert.Equal(t, []string{other}, refs)
		got, err := os.ReadFile(other)
		require.NoError(t, err)
		assert.Contains(t, string(got), filepath.ToSlash(dst))
	})
	t.Run("MissingSourceIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		_, err := database.moveFile(t.Context(), filepath.Join(dir, "none.go"), filepath.Join(dir, "x.go"), false)
		assert.ErrorContains(t, err, "failed to move")
	})
	t.Run("MissingSourceWithHistoryIsAReadError", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		_, err := database.moveFile(t.Context(), filepath.Join(dir, "none.go"), filepath.Join(dir, "x.go"), false)
		assert.ErrorContains(t, err, "failed to read")
	})
}

func TestDB_moveDirectory(t *testing.T) {
	populate := func(t *testing.T, database *DB, dir string) (string, string) {
		src, dst := filepath.Join(dir, "lib", "pkg"), filepath.Join(dir, "lib", "renamed")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(src, "a.go"), Content: "package pkg\n\nfunc InA() {}\n"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(src, "deep", "b.go"), Content: "package deep\n\nfunc InB() {}\n"}))
		return src, dst
	}

	t.Run("MovesTheTreeAndReindexesEveryFile", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := populate(t, database, dir)

		_, err := database.moveDirectory(t.Context(), src, dst, false)
		require.NoError(t, err)
		assert.NoDirExists(t, src)
		assert.FileExists(t, filepath.Join(dst, "deep", "b.go"))
		a := database.findNode("InA")
		require.NotNil(t, a)
		assert.Equal(t, filepath.ToSlash(filepath.Join(dst, "a.go")), a.FilePath)
		b := database.findNode("InB")
		require.NotNil(t, b)
		assert.Equal(t, filepath.ToSlash(filepath.Join(dst, "deep", "b.go")), b.FilePath)
	})
	t.Run("RecordsOneMovePerFile", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		src, dst := populate(t, database, dir)
		head := database.History.Head(t.Context())

		_, err := database.moveDirectory(t.Context(), src, dst, false)
		require.NoError(t, err)
		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{After: head})
		require.NoError(t, err)
		require.Len(t, records, 2)
		for _, rec := range records {
			assert.Equal(t, model.OpMove, rec.Op)
			assert.Contains(t, rec.Note, "move directory")
		}
	})
	t.Run("MissingSourceIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		_, err := database.moveDirectory(t.Context(), filepath.Join(dir, "none"), filepath.Join(dir, "x"), false)
		assert.ErrorContains(t, err, "failed to move")
	})
	t.Run("UpdateRefsRewritesReferencesToTheFolder", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := populate(t, database, dir)
		other := filepath.Join(dir, "main.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: other, Content: "package main\n\n// uses " + filepath.ToSlash(src) + "/a.go\nfunc main() {}\n"}))

		refs, err := database.moveDirectory(t.Context(), src, dst, true)
		require.NoError(t, err)
		assert.Contains(t, refs, other)
	})
}

// seedReplaceDB writes files into a fresh temp project, indexes it and returns the DB.
func seedReplaceDB(t *testing.T, files map[string]string) *DB {
	t.Helper()
	st := newStore(t)
	for name, content := range files {
		require.NoError(t, st.Write(t.Context(), name, []byte(content)))
	}
	d := dbOn(t, st)
	require.NoError(t, d.Index(t.Context(), ""))
	return d
}

func TestDB_closestLines(t *testing.T) {
	d := seedReplaceDB(t, map[string]string{
		"a.go": "package main\n\nfunc HandleRequest() {}\n\nfunc other() {\n\tHandleRequest()\n}\n",
	})

	t.Run("lists lines containing the longest word", func(t *testing.T) {
		out := d.closestLines(t.Context(), "HandleRequest(  )")
		assert.Contains(t, out, `Lines that contain "HandleRequest"`)
		assert.Contains(t, out, "HandleRequest()")
	})
	t.Run("case-insensitive match", func(t *testing.T) {
		out := d.closestLines(t.Context(), "handlerequest;;")
		assert.Contains(t, out, "HandleRequest")
	})
	t.Run("longest word wins", func(t *testing.T) {
		out := d.closestLines(t.Context(), "func HandleRequest")
		assert.Contains(t, out, `Lines that contain "HandleRequest"`)
		assert.NotContains(t, out, `Lines that contain "func"`)
	})
	t.Run("word shorter than three characters gives nothing", func(t *testing.T) {
		assert.Empty(t, d.closestLines(t.Context(), "ab ( ) {"))
		assert.Empty(t, d.closestLines(t.Context(), ""))
	})
	t.Run("no match gives nothing", func(t *testing.T) {
		assert.Empty(t, d.closestLines(t.Context(), "NoSuchWordAnywhere"))
	})
	t.Run("at most three lines", func(t *testing.T) {
		many := seedReplaceDB(t, map[string]string{
			"m.go": "package main\n\nfunc A1() { needle() }\nfunc A2() { needle() }\nfunc A3() { needle() }\nfunc A4() { needle() }\nfunc A5() { needle() }\n",
		})
		out := many.closestLines(t.Context(), "needle!")
		assert.Equal(t, 3, strings.Count(out, "\n  "))
	})
}

func TestDB_replaceGuard(t *testing.T) {
	t.Run("more files than a handful are refused", func(t *testing.T) {
		files := map[string]string{}
		for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
			files[n+".go"] = "package main\n\n// TODO later\n\nfunc " + n + "() {}\n"
		}
		d := seedReplaceDB(t, files)
		err := d.replaceGuard(t.Context(), "TODO later")
		assert.ErrorContains(t, err, "appears in 6 files")
		assert.ErrorContains(t, err, "--all")
	})
	t.Run("the one place inside a declaration is refused with the command that edits it", func(t *testing.T) {
		d := seedReplaceDB(t, map[string]string{"a.go": "package main\n\nfunc Only() {\n\tprintln(\"unique text\")\n}\n"})
		err := d.replaceGuard(t.Context(), "unique text")
		assert.ErrorContains(t, err, "occurs only once")
		assert.ErrorContains(t, err, "update function Only")
	})
	t.Run("the same text in a few files passes", func(t *testing.T) {
		d := seedReplaceDB(t, map[string]string{
			"a.go": "package main\n\nfunc a() { println(\"shared\") }\n",
			"b.go": "package main\n\nfunc b() { println(\"shared\") }\n",
		})
		assert.NoError(t, d.replaceGuard(t.Context(), "shared"))
	})
}

func TestDB_MoveFolder(t *testing.T) {
	t.Run("moves the folder and records every file", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"a/x.go": "package a\n\nfunc X() {}\n", "a/sub/y.txt": "y"})
		database := historyOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		_, err := database.MoveFolder(t.Context(), "a", "lib/b", model.MoveOptions{})
		require.NoError(t, err)
		assert.True(t, missing(t, st, "a"))
		assert.Equal(t, "y", readStore(t, st, "lib/b/sub/y.txt"))
		assert.Equal(t, "lib/b/x.go", database.findNode("X").FilePath)
		recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		assert.Len(t, recs, 2)
	})
	t.Run("DescriptorsFollowMoveAndDelete", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "web/serve.go", "Serves.", DescriptorOptions{})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "web", "The web layer.", DescriptorOptions{})
		require.NoError(t, err)

		_, err = database.MoveFolder(t.Context(), "web", "site", model.MoveOptions{})
		require.NoError(t, err)
		got, err := database.GetDescriptor(t.Context(), "site")
		require.NoError(t, err)
		assert.Equal(t, "The web layer.", got.Text)
		got, err = database.GetDescriptor(t.Context(), "site/serve.go")
		require.NoError(t, err)
		assert.Equal(t, "Serves.", got.Text)
		_, err = database.GetDescriptor(t.Context(), "web")
		assert.Error(t, err, "nothing is left at the old path")

		require.NoError(t, database.DeleteFile(t.Context(), "site/serve.go"))
		_, err = database.GetDescriptor(t.Context(), "site/serve.go")
		assert.Error(t, err)
		require.NoError(t, database.DeleteFolder(t.Context(), "site"))
		store, _ := database.descs(t.Context())
		assert.Empty(t, store.All())
	})
	t.Run("Directory", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		srcDir := filepath.Join(tempDir, "pkg1")
		dstDir := filepath.Join(tempDir, "pkg2")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "a.go"), Content: "package main\nfunc dirMoveA() {}"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "b.go"), Content: "package main\nfunc dirMoveB() {}"}))

		_, err := database.MoveFolder(t.Context(), srcDir, dstDir, model.MoveOptions{})
		require.NoError(t, err)

		_, statErr := os.Stat(srcDir)
		assert.True(t, os.IsNotExist(statErr))

		nodeA := database.findNode("dirMoveA")
		require.NotNil(t, nodeA)
		assert.Equal(t, filepath.ToSlash(filepath.Join(dstDir, "a.go")), filepath.ToSlash(nodeA.FilePath))

		nodeB := database.findNode("dirMoveB")
		require.NotNil(t, nodeB)
		assert.Equal(t, filepath.ToSlash(filepath.Join(dstDir, "b.go")), filepath.ToSlash(nodeB.FilePath))
	})
	t.Run("RecordsHistoryPerFile", func(t *testing.T) {
		database, tempDir := setupHistoryDB(t)
		srcDir := filepath.Join(tempDir, "pkg1")
		dstDir := filepath.Join(tempDir, "pkg2")

		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(srcDir, "a.go"), Content: "package main\nfunc histMoveA() {}"}))

		_, err := database.MoveFolder(t.Context(), srcDir, dstDir, model.MoveOptions{})
		require.NoError(t, err)

		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: filepath.Join(dstDir, "a.go")})
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, "move", string(records[0].Op))
		assert.Equal(t, filepath.Join(srcDir, "a.go"), records[0].Path)
		assert.Equal(t, filepath.Join(dstDir, "a.go"), records[0].DestPath)
	})
	t.Run("a file is refused with the command that moves one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		writeTestFile(t, filepath.Join(dir, "a.go"), "package a\n")
		_, err := database.MoveFolder(t.Context(), filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go"), model.MoveOptions{})
		assert.ErrorContains(t, err, "is a file -- use: move file")
		assert.FileExists(t, filepath.Join(dir, "a.go"))
	})
}

func TestDB_UpdateType(t *testing.T) {
	t.Run("ATypeCanBeReplacedToo", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))

		_, err := database.UpdateType(t.Context(), "Box", "type Box struct {\n\tN int\n\tName string\n}")

		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		assert.Contains(t, string(got), "Name string")
		assert.Contains(t, string(got), "// Old doc.", "another declaration is untouched")
	})
	t.Run("a function is refused with the command that updates one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.UpdateType(t.Context(), "Run", "type Run int")
		assert.ErrorContains(t, err, "use: update function Run")
	})
}

func TestDB_DeleteType(t *testing.T) {
	t.Run("deletes a type with its doc comment", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		node, err := database.DeleteType(t.Context(), "Box")
		require.NoError(t, err)
		assert.Equal(t, "Box", node.Name)
		assert.NotContains(t, readFile(t, path), "type Box")
		assert.Contains(t, readFile(t, path), "func Run")
	})
	t.Run("a function is refused with the command that deletes one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.DeleteType(t.Context(), "Run")
		assert.ErrorContains(t, err, "use: delete function Run")
	})
}

func TestDB_movedNode(t *testing.T) {
	database, dir := setupTestDB(t)
	dst := filepath.Join(dir, "q.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package p\n\n// Box boxes.\ntype Box struct{}\n"}))
	box := &model.Node{Name: "Box", Type: "type"}

	t.Run("the declaration that starts at the line, its doc comment first", func(t *testing.T) {
		got, err := database.movedNode(box, dst, 3)
		require.NoError(t, err)
		assert.Equal(t, 4, got.Line)
	})
	t.Run("none there is not found", func(t *testing.T) {
		_, err := database.movedNode(box, dst, 1)
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestDB_MoveType(t *testing.T) {
	t.Run("moves a type to another file", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := filepath.Join(dir, "p.go"), filepath.Join(dir, "q.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: declSource}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: dst, Content: "package p\n"}))
		node, err := database.MoveType(t.Context(), "Box", dst, 1)
		require.NoError(t, err)
		assert.Equal(t, dst, node.FilePath, "the node is at its new place")
		assert.NotContains(t, readFile(t, src), "type Box")
		assert.Contains(t, readFile(t, dst), "type Box")
	})
	t.Run("a function is refused with the command that moves one", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.MoveType(t.Context(), "Run", path, 0)
		assert.ErrorContains(t, err, "use: move function Run")
	})
}

func TestDB_deleteDeclaration(t *testing.T) {
	t.Run("deletes the declaration of the kind asked for", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.deleteDeclaration(t.Context(), "Second", DeclFunction)
		require.NoError(t, err)
		assert.NotContains(t, readFile(t, path), "Second")
	})
	t.Run("an unknown name is an error", func(t *testing.T) {
		database, _ := setupTestDB(t)
		_, err := database.deleteDeclaration(t.Context(), "Nope", DeclType)
		assert.Error(t, err)
	})
}

func TestDB_updateDeclaration(t *testing.T) {
	t.Run("replaces the declaration of the kind asked for", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.updateDeclaration(t.Context(), "Box", "type Box struct{ M int }", DeclType)
		require.NoError(t, err)
		assert.Contains(t, readFile(t, path), "M int")
	})
	t.Run("the other kind is refused", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		var mismatch *KindMismatchError
		_, err := database.updateDeclaration(t.Context(), "Box", "func Box() {}", DeclFunction)
		assert.ErrorAs(t, err, &mismatch)
	})
}

func TestDB_moveDeclaration(t *testing.T) {
	t.Run("repositions within its own file", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.moveDeclaration(t.Context(), "Second", path, 1, DeclFunction)
		require.NoError(t, err)
		src := readFile(t, path)
		assert.Less(t, strings.Index(src, "func Second"), strings.Index(src, "func Run"))
	})
	t.Run("a destination line inside the declaration is refused", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))
		_, err := database.moveDeclaration(t.Context(), "Run", path, 5, DeclFunction)
		assert.ErrorContains(t, err, "falls inside")
	})
	t.Run("a missing destination names the command that creates it", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.moveDeclaration(t.Context(), "Run", filepath.Join(dir, "none.go"), 0, DeclFunction)
		assert.ErrorContains(t, err, "'create file'")
	})
}

func TestDB_move(t *testing.T) {
	t.Run("renames a file and carries its descriptor", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src, dst := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package a\n"}))
		info, err := database.Layout.Store.Stat(t.Context(), src)
		require.NoError(t, err)
		_, err = database.move(t.Context(), src, dst, info, model.MoveOptions{})
		require.NoError(t, err)
		assert.FileExists(t, dst)
		assert.NoFileExists(t, src)
	})
	t.Run("a blacklisted destination is refused", func(t *testing.T) {
		database, dir := setupTestDB(t)
		src := filepath.Join(dir, "a.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: src, Content: "package a\n"}))
		bl, err := compileBlacklist(defaultPatterns)
		require.NoError(t, err)
		database.Blacklist = bl
		info, err := database.Layout.Store.Stat(t.Context(), src)
		require.NoError(t, err)
		_, err = database.move(t.Context(), src, filepath.Join(dir, "Makefile"), info, model.MoveOptions{})
		assert.ErrorContains(t, err, "blacklisted")
		assert.FileExists(t, src)
	})
}

func TestDB_rename(t *testing.T) {
	t.Run("moves a file to another name", func(t *testing.T) {
		database := dbOn(t, newStore(t))
		writeStore(t, database.Layout.Store, map[string]string{"a.md": "a"})
		require.NoError(t, database.rename(t.Context(), "a.md", "b.md"))
		assert.Equal(t, "a", readStore(t, database.Layout.Store, "b.md"))
		assert.True(t, missing(t, database.Layout.Store, "a.md"))
	})
	t.Run("a change of case only goes through a temporary name", func(t *testing.T) {
		database := dbOn(t, newStore(t))
		writeStore(t, database.Layout.Store, map[string]string{"readme.md": "r"})
		require.NoError(t, database.rename(t.Context(), "readme.md", "README.md"))
		assert.Equal(t, "r", readStore(t, database.Layout.Store, "README.md"))
		entries, err := database.Layout.Store.List(t.Context(), "", false)
		require.NoError(t, err)
		assert.Len(t, entries, 1, "no temporary name is left")
	})
}
