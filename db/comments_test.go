package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_DeleteComment(t *testing.T) {
	t.Run("AFileLosesEveryCommentButKeepsDirectivesAndStrings", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: commentedSource}))

		res, err := database.DeleteComment(t.Context(), path, model.CommentOptions{})
		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		text := string(got)

		assert.Contains(t, text, "//go:build linux", "a build constraint is a directive, not a comment")
		assert.Contains(t, text, `"see https://example.com // not a comment"`, "a marker inside a string is not a comment")
		for _, gone := range []string{"Package p does", "Helper greets", "It prints", "say hello", "trailing", "block", "Other does", "// one"} {
			assert.NotContains(t, text, gone)
		}
		assert.Equal(t, 8, res.Removed)
		assert.Equal(t, 1, res.Kept)
		assert.Equal(t, []string{path}, res.Files)
		assert.Contains(t, text, "func Other() int {\n\treturn 1\n}", "the code of the line stays when its trailing comment goes")
	})
	t.Run("ANodeScopeTouchesOnlyThatDeclaration", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: commentedSource}))

		res, err := database.DeleteComment(t.Context(), path+":Helper", model.CommentOptions{})
		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		text := string(got)

		assert.Equal(t, 5, res.Removed, "the doc comment (two lines), and the three inside")
		assert.NotContains(t, text, "Helper greets")
		assert.NotContains(t, text, "say hello")
		assert.Contains(t, text, "Other does another thing", "another function keeps its comment")
		assert.Contains(t, text, "Package p does things", "the package comment is outside the function")
		assert.Contains(t, text, "// one")
	})
	t.Run("DocOnlyKeepsTheCommentsInsideBodies", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: commentedSource}))

		_, err := database.DeleteComment(t.Context(), path, model.CommentOptions{DocOnly: true})
		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		text := string(got)

		assert.NotContains(t, text, "Helper greets")
		assert.NotContains(t, text, "Other does another thing")
		assert.Contains(t, text, "say hello", "a comment inside a body is not a doc comment")
		assert.Contains(t, text, "// one")
	})
	t.Run("AFolderCoversItsFilesAndSaysWhatItCouldNotRead", func(t *testing.T) {
		database, dir := setupTestDB(t)
		a := filepath.Join(dir, "sub", "a.go")
		b := filepath.Join(dir, "sub", "deeper", "b.go")
		outside := filepath.Join(dir, "other", "c.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: a, Content: "package sub\n\n// A does a.\nfunc A() {}\n"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: b, Content: "package deeper\n\n// B does b.\nfunc B() {}\n"}))
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: outside, Content: "package other\n\n// C does c.\nfunc C() {}\n"}))

		res, err := database.DeleteComment(t.Context(), filepath.Join(dir, "sub"), model.CommentOptions{})
		require.NoError(t, err)

		assert.Equal(t, 2, res.Removed)
		gotA, _ := os.ReadFile(a)
		gotB, _ := os.ReadFile(b)
		gotC, _ := os.ReadFile(outside)
		assert.NotContains(t, string(gotA), "A does a")
		assert.NotContains(t, string(gotB), "B does b")
		assert.Contains(t, string(gotC), "C does c", "a file outside the folder is left alone")
	})
	t.Run("RefusesWhatItCannotPlace", func(t *testing.T) {
		database, dir := setupTestDB(t)
		_, err := database.DeleteComment(t.Context(), filepath.Join(dir, "nothing-here"), model.CommentOptions{})
		assert.Error(t, err, "neither a path nor a function name")
	})
}

func TestAppendUnique(t *testing.T) {
	tests := []struct {
		name string
		list []string
		add  string
		want []string
	}{
		{"AppendsToNil", nil, "a", []string{"a"}},
		{"AppendsNewEntry", []string{"a"}, "b", []string{"a", "b"}},
		{"SkipsDuplicate", []string{"a", "b"}, "a", []string{"a", "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, appendUnique(tt.list, tt.add))
		})
	}
}

func TestWithin(t *testing.T) {
	ranges := [][2]int{{2, 4}, {10, 12}}
	tests := []struct {
		name string
		c    parser.Comment
		want bool
	}{
		{"InsideFirstRange", parser.Comment{StartLine: 2, EndLine: 4}, true},
		{"InsideSecondRange", parser.Comment{StartLine: 11, EndLine: 11}, true},
		{"StraddlesTheEnd", parser.Comment{StartLine: 4, EndLine: 5}, false},
		{"BetweenRanges", parser.Comment{StartLine: 6, EndLine: 7}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, within(ranges, tt.c))
		})
	}
	t.Run("NoRanges", func(t *testing.T) {
		assert.False(t, within(nil, parser.Comment{StartLine: 1, EndLine: 1}))
	})
}

func TestCutComment(t *testing.T) {
	cut := func(src, comment string) string {
		start := strings.Index(src, comment)
		require.GreaterOrEqual(t, start, 0)
		return cutComment(src, parser.Comment{Start: start, End: start + len(comment)})
	}
	t.Run("OwnLineTakesTheLineBreak", func(t *testing.T) {
		assert.Equal(t, "a\nb\n", cut("a\n// gone\nb\n", "// gone"))
	})
	t.Run("IndentedOwnLineGoesEntirely", func(t *testing.T) {
		assert.Equal(t, "a\n\tb\n", cut("a\n\t// gone\n\tb\n", "// gone"))
	})
	t.Run("TrailingTakesTheSpacesBeforeIt", func(t *testing.T) {
		assert.Equal(t, "x := 1\ny\n", cut("x := 1   // gone\ny\n", "// gone"))
	})
	t.Run("MiddleOfLineKeepsTheCodeAround", func(t *testing.T) {
		assert.Equal(t, "f(a,  b)", cut("f(a, /* gone */ b)", "/* gone */"))
	})
	t.Run("LastLineWithoutBreak", func(t *testing.T) {
		assert.Equal(t, "a\n", cut("a\n// gone", "// gone"))
	})
	t.Run("BlockCommentSpanningLines", func(t *testing.T) {
		assert.Equal(t, "a\nb\n", cut("a\n/* one\ntwo */\nb\n", "/* one\ntwo */"))
	})
}

func TestIsDirective(t *testing.T) {
	check := func(src, comment, ext string) bool {
		start := strings.Index(src, comment)
		require.GreaterOrEqual(t, start, 0)
		return isDirective(src, parser.Comment{Start: start, End: start + len(comment)}, ext)
	}
	tests := []struct {
		name, src, comment, ext string
		want                    bool
	}{
		{"GoBuild", "//go:build linux\npackage p\n", "//go:build linux", ".go", true},
		{"Nolint", "x() //nolint:errcheck\n", "//nolint:errcheck", ".go", true},
		{"LegacyBuildTag", "// +build linux\npackage p\n", "// +build linux", ".go", true},
		{"Export", "//export Foo\nfunc Foo() {}\n", "//export Foo", ".go", true},
		{"Shebang", "#!/bin/sh\necho\n", "#!/bin/sh", ".sh", true},
		{"ShebangNotAtStartIsOrdinary", "echo\n#!/bin/sh\n", "#!/bin/sh", ".sh", false},
		{"TsIgnore", "/* @ts-ignore */\nx\n", "/* @ts-ignore */", ".ts", true},
		{"EslintDisable", "// eslint-disable-next-line\nx\n", "// eslint-disable-next-line", ".js", true},
		{"GeneratedMarker", "// Code generated by x. DO NOT EDIT.\n", "// Code generated by x. DO NOT EDIT.", ".go", true},
		{"CgoPreamble", "// #include <stdio.h>\nimport \"C\"\n", "// #include <stdio.h>", ".go", true},
		{"CommentAboveOtherImportIsOrdinary", "// hello\nimport \"fmt\"\n", "// hello", ".go", false},
		{"ProseIsOrdinary", "// Helper greets.\nfunc Helper() {}\n", "// Helper greets.", ".go", false},
		{"ProseMentioningNolintMidSentence", "// we never use nolint here\n", "// we never use nolint here", ".go", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, check(tt.src, tt.comment, tt.ext))
		})
	}
}

func TestDB_docRanges(t *testing.T) {
	database, dir := setupTestDB(t)
	path := filepath.Join(dir, "p.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: commentedSource}))

	t.Run("ListsTheDocCommentOfEachDeclaration", func(t *testing.T) {
		ranges := database.docRanges(path)
		require.ElementsMatch(t, [][2]int{{8, 9}, {16, 16}}, ranges, "Helper (two lines) and Other (one line)")
		for _, r := range ranges {
			assert.LessOrEqual(t, r[0], r[1])
		}
	})
	t.Run("UnknownFileHasNone", func(t *testing.T) {
		assert.Empty(t, database.docRanges(filepath.Join(dir, "missing.go")))
	})
}

func TestDB_commentTargets(t *testing.T) {
	database, dir := setupTestDB(t)
	a := filepath.Join(dir, "sub", "a.go")
	b := filepath.Join(dir, "sub", "b.go")
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: a, Content: "package sub\n\n// A does a.\nfunc A() {}\n"}))
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: b, Content: "package sub\n\n// B does b.\nfunc B() {}\n"}))

	t.Run("AFileIsOneWholeTarget", func(t *testing.T) {
		targets, err := database.commentTargets(t.Context(), a)
		require.NoError(t, err)
		assert.Equal(t, []commentTarget{{path: a}}, targets)
	})
	t.Run("AFolderIsItsIndexedFilesSorted", func(t *testing.T) {
		targets, err := database.commentTargets(t.Context(), filepath.Join(dir, "sub"))
		require.NoError(t, err)
		require.Len(t, targets, 2)
		assert.Equal(t, a, targets[0].path)
		assert.Equal(t, b, targets[1].path)
		assert.True(t, targets[0].fromFolder)
		assert.Nil(t, targets[0].lines)
	})
	t.Run("AFolderWithNoIndexedFilesIsAnError", func(t *testing.T) {
		empty := filepath.Join(dir, "empty")
		require.NoError(t, os.MkdirAll(empty, 0755))
		_, err := database.commentTargets(t.Context(), empty)
		assert.ErrorContains(t, err, "no indexed files")
	})
	t.Run("ANodeNameIsItsLineRange", func(t *testing.T) {
		targets, err := database.commentTargets(t.Context(), "A")
		require.NoError(t, err)
		require.Len(t, targets, 1)
		assert.Equal(t, a, targets[0].path)
		require.NotNil(t, targets[0].lines)
		assert.LessOrEqual(t, targets[0].lines[0], 3, "the range starts at the doc comment")
		assert.GreaterOrEqual(t, targets[0].lines[1], 4)
		assert.False(t, targets[0].fromFolder)
	})
	t.Run("NeitherPathNorNameIsAnError", func(t *testing.T) {
		_, err := database.commentTargets(t.Context(), "NoSuchThing")
		assert.ErrorContains(t, err, "is not a folder, a file, or the name of a function or type")
	})
}

func TestDB_deleteCommentsIn(t *testing.T) {
	setup := func(t *testing.T) (*DB, string) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: commentedSource}))
		return database, path
	}

	t.Run("RemovesCommentsAndReportsCounts", func(t *testing.T) {
		database, path := setup(t)
		removed, kept, err := database.deleteCommentsIn(t.Context(), commentTarget{path: path}, false, "note")
		require.NoError(t, err)
		assert.Equal(t, 8, removed)
		assert.Equal(t, 1, kept)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(got), "trailing")
	})
	t.Run("DocOnlyKeepsInnerComments", func(t *testing.T) {
		database, path := setup(t)
		_, _, err := database.deleteCommentsIn(t.Context(), commentTarget{path: path}, true, "note")
		require.NoError(t, err)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(got), "Helper greets")
		assert.Contains(t, string(got), "say hello")
	})
	t.Run("NothingToRemoveLeavesTheFileAlone", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "q.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package q\n\nfunc Q() {}\n"}))
		before, err := os.ReadFile(path)
		require.NoError(t, err)
		removed, kept, err := database.deleteCommentsIn(t.Context(), commentTarget{path: path}, false, "note")
		require.NoError(t, err)
		assert.Zero(t, removed)
		assert.Zero(t, kept)
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after))
	})
	t.Run("MissingFileIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		_, _, err := database.deleteCommentsIn(t.Context(), commentTarget{path: filepath.Join(dir, "none.go")}, false, "note")
		assert.ErrorContains(t, err, "failed to read")
	})
	t.Run("UnsupportedExtensionIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "notes.xyz")
		require.NoError(t, os.WriteFile(path, []byte("hello"), 0644))
		_, _, err := database.deleteCommentsIn(t.Context(), commentTarget{path: path}, false, "note")
		assert.Error(t, err)
	})
}

func TestDB_rewriteFile(t *testing.T) {
	t.Run("WritesContentAndReparses", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "r.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package r\n\nfunc Old() {}\n"}))

		require.NoError(t, database.rewriteFile(t.Context(), path, "package r\n\nfunc Old() {}\n", "package r\nfunc New() {}\n", "note"))

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(got), "func New() {}")
		assert.Nil(t, database.findNode("Old"), "the graph is brought up to date")
		assert.NotNil(t, database.findNode("New"))
	})
	t.Run("RecordsHistoryWhenEnabled", func(t *testing.T) {
		database, dir := setupHistoryDB(t)
		path := filepath.Join(dir, "r.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package r\n\nfunc Old() {}\n"}))

		require.NoError(t, database.rewriteFile(t.Context(), path, "package r\n\nfunc Old() {}\n", "package r\n\nfunc New() {}\n", "my note"))

		records, err := database.History.ListChange(t.Context(), model.ChangeFilter{Path: path})
		require.NoError(t, err)
		require.Len(t, records, 2)
		assert.Equal(t, model.OpUpdate, records[1].Op)
		assert.Equal(t, "my note", records[1].Note)
	})
	t.Run("BlacklistedPathIsRefused", func(t *testing.T) {
		database, dir := setupTestDB(t)
		database.Blacklist = denyMakefiles(t)
		path := filepath.Join(dir, "Makefile")
		require.NoError(t, os.WriteFile(path, []byte("all:\n"), 0644))
		err := database.rewriteFile(t.Context(), path, "all:\n", "changed\n", "note")
		assert.ErrorContains(t, err, "blacklisted")
		got, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		assert.Equal(t, "all:\n", string(got))
	})
	t.Run("PathOutsideProjectRootIsRefused", func(t *testing.T) {
		database, _ := setupTestDB(t)
		outside := filepath.Join("..", "x.go")
		err := database.rewriteFile(t.Context(), outside, "", "package x\n", "note")
		assert.ErrorIs(t, err, store.ErrBadPath)
		assert.NoFileExists(t, outside)
	})
}

const commentedSource = `//go:build linux

// Package p does things.
package p

import "fmt"

// Helper greets.
// It prints.
func Helper() {
	// say hello
	fmt.Println("see https://example.com // not a comment") // trailing
	/* block */
}

// Other does another thing.
func Other() int {
	return 1 // one
}
`
