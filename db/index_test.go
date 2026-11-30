package db

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

func TestDB_SaveIndex(t *testing.T) {
	t.Run("a save is loaded back through another cache", func(t *testing.T) {
		st := newStore(t)
		database := dbOn(t, st)
		database.nodes["main"] = []*model.Node{{Name: "main", Type: "func"}}
		database.varIndex["x"] = append(database.varIndex["x"], &model.Node{Name: "x", Type: "variable"})
		database.edges = append(database.edges, &model.Edge{Source: "main", Target: "helper", Type: "calls"})
		require.NoError(t, database.SaveIndex(t.Context()))

		loadedDB := loadOn(t, st)
		mainNode := loadedDB.findNode("main")
		require.NotNil(t, mainNode)
		assert.Equal(t, "func", mainNode.Type)
		xVars := loadedDB.ListVariable("x", "")
		require.Len(t, xVars, 1)
		assert.Equal(t, "variable", xVars[0].Type)
		require.Len(t, loadedDB.edges, 1)
		assert.Equal(t, "main", loadedDB.edges[0].Source)
	})

	// Regression test: SaveIndex must hydrate the full graph before
	// serializing, or a save taken right after a mutation that never needed
	// to touch other files (like CreateFile) would drop every previously
	// indexed file from the rebuilt index.
	t.Run("a save after CreateFile keeps the previously indexed nodes", func(t *testing.T) {
		st := newStore(t)
		original := dbOn(t, st)
		require.NoError(t, original.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package main\nfunc FuncA() {}"}))
		require.NoError(t, original.SaveIndex(t.Context()))

		reloaded := loadOn(t, st)
		require.NoError(t, reloaded.CreateFile(t.Context(), &model.File{Path: "b.go", Content: "package main\nfunc FuncB() {}"}))
		require.NoError(t, reloaded.SaveIndex(t.Context()))

		final := loadOn(t, st)
		assert.NotNil(t, final.findNode("FuncA"), "FuncA must survive a save triggered by an unrelated CreateFile")
		assert.NotNil(t, final.findNode("FuncB"))
	})

	t.Run("a cache sees what another writer saved meanwhile", func(t *testing.T) {
		st := newStore(t)
		writer, reader := dbOn(t, st), dbOn(t, st)
		require.NoError(t, writer.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\nfunc One() {}"}))
		require.NoError(t, writer.SaveIndex(t.Context()))
		require.NoError(t, reader.LoadIndex(t.Context()))
		require.NotNil(t, reader.findNode("One"))

		require.NoError(t, writer.UpdateFile(t.Context(), &model.File{Path: "a.go", Content: "package a\nfunc Two() {}"}))
		require.NoError(t, writer.SaveIndex(t.Context()))
		require.NoError(t, reader.LoadIndex(t.Context()))
		assert.Nil(t, reader.findNode("One"))
		assert.NotNil(t, reader.findNode("Two"))
	})
}

func TestDB_LoadIndex(t *testing.T) {
	t.Run("RestoresEdgesImportsAndLazyNodes", func(t *testing.T) {
		src, dir := setupTestDB(t)
		path := dir + "a.go"
		require.NoError(t, src.CreateFile(t.Context(), &model.File{Path: path, Content: "package a\n\nimport \"fmt\"\n\nfunc A() { fmt.Println() }\n\nfunc B() { A() }\n"}))
		loaded := loadedFromIndex(t, src)

		assert.Empty(t, loaded.nodes, "nodes are decoded lazily, not up front")
		assert.Equal(t, []string{"B"}, loaded.callerNames("A"))
		require.Len(t, loaded.imports[path], 1)
		assert.Equal(t, "fmt", loaded.imports[path][0].Path)
		node := loaded.findNode("A")
		require.NotNil(t, node)
		assert.Equal(t, path, node.FilePath)
	})
	t.Run("MissingIndexIsNotFound", func(t *testing.T) {
		database, _ := setupTestDB(t)
		assert.ErrorIs(t, database.LoadIndex(t.Context()), store.ErrNotFound)
		assert.Nil(t, database.index, "a failed load leaves the DB untouched")
	})
	t.Run("IndexWithoutImportsGetsAnEmptyMap", func(t *testing.T) {
		database, _ := setupTestDB(t)
		ix, err := indexerOf(database.Layout)
		require.NoError(t, err)
		require.NoError(t, ix.Create())
		ix.Meta = thinIndex{NodeOffsets: map[string][]int64{}, VarOffsets: map[string][]int64{}}
		require.NoError(t, ix.SaveMeta(t.Context()))

		require.NoError(t, database.LoadIndex(t.Context()))
		require.NotNil(t, database.imports)
		assert.NotPanics(t, func() { database.imports["x.go"] = nil })
	})
	t.Run("ReplacesWhateverWasInMemory", func(t *testing.T) {
		src, _ := newShapesDB(t)
		require.NoError(t, src.SaveIndex(t.Context()))

		other := dbOn(t, src.Layout.Store)
		require.NoError(t, other.parseContent("o.go", []byte("package o\n\nfunc Other() {}\n")))
		require.NoError(t, other.LoadIndex(t.Context()))
		assert.Nil(t, other.findNode("Other"))
		assert.NotNil(t, other.findNode("Helper"))
	})
}

// benchIndex is a DB on store/local holding a symbol index of a realistic
// size: 2000 files of 15 functions with a variable each (30000 nodes and
// 30000 variables).
func benchIndex(b *testing.B) *DB {
	b.Helper()
	database := dbOn(b, newStore(b))
	for f := range 2000 {
		path := "pkg" + strconv.Itoa(f%40) + "/f" + strconv.Itoa(f) + ".go"
		for n := range 15 {
			name := "F" + strconv.Itoa(f) + "_" + strconv.Itoa(n)
			database.nodes[name] = []*model.Node{{Name: name, Type: "func", FilePath: path, Line: n*3 + 1, EndLine: n*3 + 3,
				Children: []*model.Node{{Name: "v" + strconv.Itoa(n), Type: "variable", FilePath: path, Scope: name}}}}
			database.varIndex["v"+strconv.Itoa(f)+"_"+strconv.Itoa(n)] = database.nodes[name][0].Children
		}
	}
	return database
}

// BenchmarkDB_SaveIndex is the save of a mutating command: the data file is
// written into the cache and pushed to the store, then the sidecar.
func BenchmarkDB_SaveIndex(b *testing.B) {
	database := benchIndex(b)
	b.ReportAllocs()
	for b.Loop() {
		require.NoError(b, database.SaveIndex(b.Context()))
	}
}

// BenchmarkDB_LoadIndex is the load of a command: "pull" with a cache of its
// own that downloads the data file every time, as on another machine after a
// save; "cached" with a cache that already holds the current index (one Stat
// of the data file, no download).
func BenchmarkDB_LoadIndex(b *testing.B) {
	writer := benchIndex(b)
	require.NoError(b, writer.SaveIndex(b.Context()))
	b.Run("pull", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			reader := dbOn(b, writer.Layout.Store)
			require.NoError(b, reader.LoadIndex(b.Context()))
			require.NoError(b, reader.Close())
		}
	})
	b.Run("cached", func(b *testing.B) {
		reader := dbOn(b, writer.Layout.Store)
		b.ReportAllocs()
		for b.Loop() {
			require.NoError(b, reader.LoadIndex(b.Context()))
		}
	})
}
