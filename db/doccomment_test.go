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

func TestStripCommentMarkers(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"LineComment", "// Run does x.", "Run does x."},
		{"TripleSlash", "/// Run does x.", "Run does x."},
		{"HashComment", "# Run does x.", "Run does x."},
		{"BlockOpenAndClose", "/* Run does x. */", "Run does x."},
		{"DocBlockOpen", "/** Run does x.", "Run does x."},
		{"BlockContinuationStar", " * Run does x.", "Run does x."},
		{"BlockClose", " */", ""},
		{"IndentedLine", "\t\t// indented", "indented"},
		{"BlankLineStaysBlank", "   ", ""},
		{"MarkerOnly", "//", ""},
		{"PlainText", "no markers here", "no markers here"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, stripCommentMarkers(tt.in))
		})
	}
}

func TestDocText(t *testing.T) {
	lines := []string{"package p", "// Run does x.", "//", "// It is fast.", "func Run() {}"}
	tests := []struct {
		name       string
		start, end int
		want       string
	}{
		{"WholeComment", 2, 4, "Run does x.\n\nIt is fast."},
		{"SingleLine", 2, 2, "Run does x."},
		{"EndBeforeStartCollapsesToTheStartLine", 4, 2, "It is fast."},
		{"EndPastTheFileCollapsesToTheStartLine", 2, 99, "Run does x."},
		{"ZeroEndCollapsesToTheStartLine", 2, 0, "Run does x."},
		{"StartBeyondTheFileIsEmpty", 99, 100, ""},
		{"ZeroStartIsEmpty", 0, 3, ""},
		{"NegativeStartIsEmpty", -1, 3, ""},
		{"BlankEdgesAreTrimmed", 3, 4, "It is fast."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, docText(lines, tt.start, tt.end))
		})
	}
}

func TestDB_docComment(t *testing.T) {
	database := descriptorFixture(t)

	t.Run("ReturnsTheMultiLineCommentAsProse", func(t *testing.T) {
		node := database.findNode("Run")
		require.NotNil(t, node)
		assert.Equal(t, "Run drives one turn.\nIt plans and acts.", database.docComment(t.Context(), node))
	})
	t.Run("NodeWithoutACommentIsEmpty", func(t *testing.T) {
		node := database.findNode("helper")
		require.NotNil(t, node)
		assert.Empty(t, database.docComment(t.Context(), node))
	})
	t.Run("UnreadableFileIsEmpty", func(t *testing.T) {
		assert.Empty(t, database.docComment(t.Context(), &model.Node{FilePath: "gone.go", CommentStartLine: 1, CommentEndLine: 1}))
	})
	t.Run("reads the file", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"p/a.go": "package a\n\n// A does a.\nfunc A() {}\n"})
		assert.Equal(t, "A does a.", dbOn(t, st).docComment(t.Context(), &model.Node{FilePath: "p/a.go", Line: 4, CommentStartLine: 3, CommentEndLine: 3}))
	})
}

func TestDB_commentBlock(t *testing.T) {
	database, err := New(nil)
	require.NoError(t, err)

	t.Run("LineStyleLanguage", func(t *testing.T) {
		got, err := database.commentBlock("a.go", "One.\n\nTwo.", "\t")
		require.NoError(t, err)
		assert.Equal(t, "\t// One.\n\t//\n\t// Two.", got)
	})
	t.Run("PythonUsesHash", func(t *testing.T) {
		got, err := database.commentBlock("a.py", "One.", "")
		require.NoError(t, err)
		assert.Equal(t, "# One.", got)
	})
	t.Run("LanguageWithoutAGrammarIsAnError", func(t *testing.T) {
		_, err := database.commentBlock("a.unknownext", "One.", "")
		assert.ErrorContains(t, err, "no grammar for a.unknownext")
	})
	t.Run("SingleLine", func(t *testing.T) {
		got, err := database.commentBlock("a.go", "Only.", "")
		require.NoError(t, err)
		assert.False(t, strings.Contains(got, "\n"))
	})
}

func TestDB_setDocComment(t *testing.T) {
	t.Run("ReplacesAnExistingComment", func(t *testing.T) {
		database := descriptorFixture(t)
		node := database.findNode("Run")
		require.NotNil(t, node)

		require.NoError(t, database.setDocComment(t.Context(), node, "Run is new."))
		src, err := os.ReadFile("core/agent/run.go")
		require.NoError(t, err)
		assert.Contains(t, string(src), "package agent\n\n// Run is new.\nfunc Run()")
		assert.NotContains(t, string(src), "plans and acts")
	})
	t.Run("InsertsAboveAnUndocumentedDeclaration", func(t *testing.T) {
		database := descriptorFixture(t)
		node := database.findNode("helper")
		require.NotNil(t, node)

		require.NoError(t, database.setDocComment(t.Context(), node, "helper helps.\nTwice."))
		src, err := os.ReadFile("core/agent/run.go")
		require.NoError(t, err)
		assert.Contains(t, string(src), "// helper helps.\n// Twice.\nfunc helper() {}")
	})
	t.Run("KeepsTheIndentOfANestedDeclaration", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "m.py")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "class K:\n    def m(self):\n        pass\n"}))
		node := database.findNode("m")
		require.NotNil(t, node)

		require.NoError(t, database.setDocComment(t.Context(), node, "Method."))
		src, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(src), "    # Method.\n    def m(self):")
	})
	t.Run("MissingFileIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		err := database.setDocComment(t.Context(), &model.Node{FilePath: filepath.Join(dir, "gone.go"), Line: 1, Name: "X"}, "text")
		assert.ErrorContains(t, err, "failed to read")
	})
	t.Run("StaleLineNumberIsAnError", func(t *testing.T) {
		database := descriptorFixture(t)
		err := database.setDocComment(t.Context(), &model.Node{FilePath: "core/agent/run.go", Line: 999, Name: "Run"}, "text")
		assert.ErrorContains(t, err, "stale line number")
	})
	t.Run("UnknownCommentStyleIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "x.unknownext")
		require.NoError(t, os.WriteFile(path, []byte("thing\n"), 0o644))
		err := database.setDocComment(t.Context(), &model.Node{FilePath: path, Line: 1, Name: "thing"}, "text")
		assert.ErrorContains(t, err, "no grammar")
	})
}
