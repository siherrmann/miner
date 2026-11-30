package db

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_resolveDeclaration(t *testing.T) {
	t.Run("ARefusedKindSaysWhichCommandFits", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))

		_, err := database.resolveDeclaration("Box", DeclFunction, "get")
		var mismatch *KindMismatchError
		require.True(t, errors.As(err, &mismatch))
		assert.Equal(t, DeclType, mismatch.Have)
		assert.Contains(t, err.Error(), "Box is a type, not a function")

		node, err := database.resolveDeclaration("Run", DeclFunction, "get")
		require.NoError(t, err)
		assert.Equal(t, "Run", node.Name)
		_, err = database.resolveDeclaration("Run", "", "get")
		assert.NoError(t, err, "no kind asked for means either")
	})
	t.Run("the refusal names the command of the verb that asked", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))
		_, err := database.resolveDeclaration("Box", DeclFunction, "move")
		assert.ErrorContains(t, err, "use: move type Box")
	})
}

func TestDB_GetFunction(t *testing.T) {
	database, dir := setupTestDB(t)
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))

	t.Run("finds a function", func(t *testing.T) {
		node, err := database.GetFunction("Run")
		require.NoError(t, err)
		assert.Equal(t, "Run", node.Name)
	})
	t.Run("a type is refused with the query that takes it", func(t *testing.T) {
		_, err := database.GetFunction("Box")
		assert.ErrorContains(t, err, "use: get type Box")
	})
	t.Run("a name that is nothing is an error", func(t *testing.T) {
		_, err := database.GetFunction("Nope")
		assert.Error(t, err)
	})
}

func TestDB_GetType(t *testing.T) {
	database, dir := setupTestDB(t)
	require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "p.go"), Content: declSource}))

	t.Run("finds a type", func(t *testing.T) {
		node, err := database.GetType("Box")
		require.NoError(t, err)
		assert.Equal(t, "Box", node.Name)
	})
	t.Run("a function is refused with the query that takes it", func(t *testing.T) {
		_, err := database.GetType("Run")
		assert.ErrorContains(t, err, "use: get function Run")
	})
}

func TestDB_UpdateComment(t *testing.T) {
	t.Run("WritesOverTheDocCommentAndAbovePlainDeclarations", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))

		_, err := database.UpdateComment(t.Context(), &model.Comment{Ref: "Run", Text: "Run does the thing."})
		require.NoError(t, err)
		_, err = database.UpdateComment(t.Context(), &model.Comment{Ref: "Box", Text: "Box holds a number."})
		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		text := string(got)

		assert.Contains(t, text, "// Run does the thing.\nfunc Run()")
		assert.NotContains(t, text, "Old doc.")
		assert.Contains(t, text, "// Box holds a number.\ntype Box struct")
		assert.Contains(t, text, "\treturn 1", "the code is not touched")
	})
	t.Run("AMarkerTheModelTypedIsNotWrittenTwice", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))

		_, err := database.UpdateComment(t.Context(), &model.Comment{Ref: "Run", Text: "// Run does the thing.\n// Second line."})
		require.NoError(t, err)
		_, err = database.UpdateComment(t.Context(), &model.Comment{Ref: "Box", Text: "/* Box holds a number. */"})
		require.NoError(t, err)
		got, _ := os.ReadFile(path)
		text := string(got)

		assert.Contains(t, text, "// Run does the thing.\n// Second line.\nfunc Run()")
		assert.Contains(t, text, "// Box holds a number.\ntype Box")
		assert.NotContains(t, text, "// //")
		assert.NotContains(t, text, "/*")
	})
}

func TestDB_updateComments(t *testing.T) {
	t.Run("a batch writes one file in one call and reports the missing names", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: declSource}))

		set, err := database.UpdateComment(t.Context(), &model.Comment{Batch: true, Ref: path, Text: "Run: Run returns one.\nBox: Box holds a number,\nsecond line of it.\nNope: not in the file.\nSecond: Second does nothing."})
		require.NoError(t, err)
		assert.Equal(t, []string{"Run", "Box", "Second"}, set.Done)
		assert.Equal(t, []string{"Nope"}, set.NotFound)

		got, _ := os.ReadFile(path)
		text := string(got)
		assert.Contains(t, text, "// Run returns one.\nfunc Run()")
		assert.Contains(t, text, "// Box holds a number,\n// second line of it.\ntype Box")
		assert.Contains(t, text, "// Second does nothing.\nfunc Second()")

		_, err = database.UpdateComment(t.Context(), &model.Comment{Batch: true, Ref: path})
		assert.Error(t, err, "an empty batch is an error, not a silent success")
		_, err = database.UpdateComment(t.Context(), &model.Comment{Batch: true, Ref: path, Text: "just some words"})
		assert.Error(t, err)
	})
}

func TestDB_DeleteLine(t *testing.T) {
	t.Run("ARangeGoesInOneCall", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package p\n\nvar a = 1\nvar b = 2\nvar c = 3\n"}))

		require.NoError(t, database.DeleteLine(t.Context(), path, 3, 4))
		got, _ := os.ReadFile(path)
		assert.NotContains(t, string(got), "var a")
		assert.NotContains(t, string(got), "var b")
		assert.Contains(t, string(got), "var c = 3")
	})
}

func TestDeclKind(t *testing.T) {
	tests := []struct {
		nodeType string
		want     string
	}{
		{"func", DeclFunction},
		{"kernel", DeclFunction},
		{"type", DeclType},
		{"interface", DeclType},
		{"variable", ""},
		{"import", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run("Type_"+tt.nodeType, func(t *testing.T) {
			assert.Equal(t, tt.want, declKind(&model.Node{Type: tt.nodeType}))
		})
	}
}

func TestKindMismatchError_Error(t *testing.T) {
	t.Run("names what the declaration is and what was wanted", func(t *testing.T) {
		err := &KindMismatchError{Name: "Box", Have: DeclType, Want: DeclFunction}
		assert.Equal(t, "Box is a type, not a function", err.Error())
	})
	t.Run("a type used as a function points at the type command", func(t *testing.T) {
		err := &KindMismatchError{Name: "Foo", Have: DeclType, Want: DeclFunction, Verb: "update"}
		assert.ErrorContains(t, err, "use: update type Foo")
	})
	t.Run("a function used as a type points at the function command", func(t *testing.T) {
		err := &KindMismatchError{Name: "Bar", Have: DeclFunction, Want: DeclType, Verb: "delete"}
		assert.ErrorContains(t, err, "use: delete function Bar")
	})
	t.Run("a mismatch of an unknown kind has no advice", func(t *testing.T) {
		err := &KindMismatchError{Name: "Foo", Have: "variable", Want: DeclFunction, Verb: "update"}
		assert.Equal(t, "Foo is a variable, not a function", err.Error())
	})
}

func TestDB_plainCommentText(t *testing.T) {
	database, err := New(nil)
	require.NoError(t, err)

	tests := []struct {
		name, file, text, want string
	}{
		{"PlainTextUnchanged", "a.go", "Run does x.", "Run does x."},
		{"LineMarkerStripped", "a.go", "// Run does x.", "Run does x."},
		{"DoubledMarkerStripped", "a.go", "// // Run does x.", "Run does x."},
		{"EveryLineStripped", "a.go", "// Run does x.\n// It is fast.", "Run does x.\nIt is fast."},
		{"SurroundingSpaceTrimmed", "a.go", "  \n// Run.\n  ", "Run."},
		{"BlockMarkersStripped", "a.js", "/* Run does x. */", "Run does x."},
		{"BlockWithStars", "a.js", "/*\n * Run does x.\n * More.\n */", "Run does x.\nMore."},
		{"UnknownLanguageIsUntouched", "a.unknownext", "// keep me", "// keep me"},
		{"PythonHashMarker", "a.py", "# Run does x.", "Run does x."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, database.plainCommentText(tt.file, tt.text))
		})
	}
}

func TestDB_writeComment(t *testing.T) {
	t.Run("WritesTheDocCommentIntoTheFile", func(t *testing.T) {
		database := descriptorFixture(t)
		node := database.findNode("helper")
		require.NotNil(t, node)

		require.NoError(t, database.writeComment(t.Context(), node, "// helper helps."))
		src, err := os.ReadFile("core/agent/run.go")
		require.NoError(t, err)
		assert.Contains(t, string(src), "// helper helps.\nfunc helper() {}")
		assert.NotContains(t, string(src), "// // helper")
	})
	t.Run("ACurrentFileDescriptorStaysCurrent", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core/agent/run.go", "The run loop.", DescriptorOptions{})
		require.NoError(t, err)
		node := database.findNode("helper")
		require.NotNil(t, node)

		require.NoError(t, database.writeComment(t.Context(), node, "helper helps."))
		got, err := database.GetDescriptor(t.Context(), "core/agent/run.go")
		require.NoError(t, err)
		assert.Equal(t, model.StatusOK, got.Status, "adding a doc comment is not a change to what the file is for")
	})
	t.Run("APlannedDescriptorOfTheDeclarationIsReplacedByTheComment", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core/agent/run.go:helper", "Planned help.", DescriptorOptions{Kind: model.KindFunc})
		require.NoError(t, err)
		node := database.findNode("helper")
		require.NotNil(t, node)

		require.NoError(t, database.writeComment(t.Context(), node, "Real help."))
		got, err := database.GetDescriptor(t.Context(), "core/agent/run.go:helper")
		require.NoError(t, err)
		assert.Equal(t, "Real help.", got.Text)
	})
}

const declSource = "package p\n\n// Old doc.\nfunc Run() int {\n\treturn 1\n}\n\ntype Box struct {\n\tN int\n}\n\nfunc Second() {}\n"
