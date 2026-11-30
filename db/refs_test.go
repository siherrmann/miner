package db

import (
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refsProject indexes a module whose packages call and import each other,
// with Run declared by two types that implement Runner.
func refsProject(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"go.mod":     "module demo\n",
		"main.go":    "package main\n\nfunc Alpha() { Beta() }\n\nfunc Beta() {}\n\nfunc Gamma() {}\n\nfunc Eps() {}\n\nfunc Zeta() { Eps(); Eps() }\n",
		"other/b.go": "package other\n\nimport \"demo/lib\"\n\nfunc Beta() { lib.Helper() }\n",
		"lib/lib.go": "package lib\n\nimport \"fmt\"\n\nfunc Helper() { fmt.Println() }\n",
		"run.go":     "package main\n\ntype Runner interface {\n\tStop()\n}\n\ntype A struct{}\n\nfunc (a *A) Stop() {}\n\ntype B struct{}\n\nfunc (b *B) Stop() {}\n\nfunc halt(r Runner) { r.Stop() }\n",
	} {
		writeSourceFile(t, dir, rel, content)
	}
	database := dbOn(t, folderStore(t, dir))
	require.NoError(t, database.Index(t.Context(), "."))
	return database
}

func TestDB_ListCaller(t *testing.T) {
	database := refsProject(t)

	t.Run("path:name names the target and its callers with their place", func(t *testing.T) {
		list, err := database.ListCaller("main.go:Beta")
		require.NoError(t, err)
		require.NotNil(t, list.Target)
		assert.Equal(t, "Beta", list.Name)
		require.Len(t, list.Callers, 1)
		assert.Equal(t, model.Caller{Name: "Alpha", FilePath: "main.go", Line: 3}, list.Callers[0])
	})
	t.Run("a path:name that names nothing is an error", func(t *testing.T) {
		_, err := database.ListCaller("nowhere.go:Beta")
		assert.Error(t, err)
	})
	t.Run("a bare name defined in several files lists every file", func(t *testing.T) {
		list, err := database.ListCaller("Beta")
		require.NoError(t, err)
		assert.Nil(t, list.Target)
		assert.Equal(t, []string{"main.go", "other/b.go"}, list.Locations)
	})
	t.Run("an interface method names the interface and its implementors", func(t *testing.T) {
		list, err := database.ListCaller("Stop")
		require.NoError(t, err)
		assert.Equal(t, "Runner", list.Interface)
		assert.Equal(t, []string{"A", "B"}, list.Implementors)
	})
	t.Run("a function that calls the target twice is one caller", func(t *testing.T) {
		list, err := database.ListCaller("Eps")
		require.NoError(t, err)
		assert.Equal(t, []model.Caller{{Name: "Zeta", FilePath: "main.go", Line: 11}}, list.Callers)
	})
	t.Run("a name nothing calls has no callers", func(t *testing.T) {
		list, err := database.ListCaller("Gamma")
		require.NoError(t, err)
		assert.Empty(t, list.Callers)
	})
}

func TestDB_callerNames(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func helper() {}
	func main() {
		helper()
	}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)

	t.Run("HasCallers", func(t *testing.T) {
		callers := database.callerNames("helper")
		require.Len(t, callers, 1)
		assert.Equal(t, "main", callers[0])
	})

	t.Run("NoCallers", func(t *testing.T) {
		callers := database.callerNames("main")
		assert.Len(t, callers, 0)
	})

}

func TestDB_ListCallee(t *testing.T) {
	database := refsProject(t)

	t.Run("a callee in the project carries its place", func(t *testing.T) {
		list, err := database.ListCallee("Alpha")
		require.NoError(t, err)
		require.Len(t, list.Callees, 1)
		assert.Equal(t, "Beta", list.Callees[0].Name)
		assert.Equal(t, "main.go", list.Callees[0].FilePath)
		assert.Positive(t, list.Callees[0].Line)
	})
	t.Run("a qualified callee outside the project has no place", func(t *testing.T) {
		list, err := database.ListCallee("Helper")
		require.NoError(t, err)
		require.Len(t, list.Callees, 1)
		assert.Equal(t, model.Callee{Name: "Println", Qualifier: "fmt"}, list.Callees[0])
	})
	t.Run("path:name answers for the name it resolves to", func(t *testing.T) {
		list, err := database.ListCallee("main.go:Alpha")
		require.NoError(t, err)
		assert.Equal(t, "Alpha", list.Name)
	})
	t.Run("a path:name that names nothing is an error", func(t *testing.T) {
		_, err := database.ListCallee("nowhere.go:Alpha")
		assert.Error(t, err)
	})
	t.Run("a function that calls nothing has no callees", func(t *testing.T) {
		list, err := database.ListCallee("Gamma")
		require.NoError(t, err)
		assert.Empty(t, list.Callees)
	})
}

func TestDB_ListImport(t *testing.T) {
	database := refsProject(t)

	t.Run("a file's imports as written", func(t *testing.T) {
		imports := database.ListImport("other/b.go")
		require.Len(t, imports, 1)
		assert.Equal(t, "demo/lib", imports[0].Path)
	})
	t.Run("a file without imports has none", func(t *testing.T) {
		assert.Empty(t, database.ListImport("main.go"))
	})
}

func TestDB_ListImporter(t *testing.T) {
	database := refsProject(t)

	t.Run("the whole path matches", func(t *testing.T) {
		got := database.ListImporter("demo/lib")
		require.Len(t, got, 1)
		assert.Equal(t, "other/b.go", got[0].FilePath)
		assert.Equal(t, 3, got[0].Line)
	})
	t.Run("the last element of the path matches", func(t *testing.T) {
		assert.Len(t, database.ListImporter("lib"), 1)
	})
	t.Run("quotes and slashes around the package are ignored", func(t *testing.T) {
		assert.Len(t, database.ListImporter("\"lib/\""), 1)
	})
	t.Run("a part of an element does not match", func(t *testing.T) {
		assert.Empty(t, database.ListImporter("ib"))
	})
}
