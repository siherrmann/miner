package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCleaner_PurgeFile(t *testing.T) {
	t.Run("RemovesDanglingEdges", func(t *testing.T) {
		database, tempDir := setupTestDB(t)

		filePath := filepath.Join(tempDir, "test.go")
		content := `package main
	func helper() {}
	func main() {
		helper()
	}`
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content}))
		require.Len(t, database.callerNames("helper"), 1)

		database.cleaner.PurgeFile(database, filePath)

		assert.Nil(t, database.findNode("main"))
		assert.Nil(t, database.findNode("helper"))
		assert.Empty(t, database.callerNames("helper"), "edges sourced from the purged file should be gone too")
	})
}

func TestCleaner_UpdateReferences(t *testing.T) {
	longNew := "utils/helper222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222222.go"
	setup := func(t *testing.T) (*DB, string, string, string) {
		database, tempDir := setupTestDB(t)
		oldPath := filepath.Join(tempDir, "utils", "helper.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: oldPath, Content: "package utils\nfunc Helper() {}"}))
		callerPath := filepath.Join(tempDir, "main.go")
		// Real reference comments/imports always use forward slashes.
		relOldNative, _ := filepath.Rel(tempDir, oldPath)
		relOld := filepath.ToSlash(relOldNative)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: callerPath, Content: "package main\n// see " + relOld + " for details\nfunc main() {}"}))
		return database, tempDir, callerPath, relOld
	}
	t.Run("RewritesMentioningFile", func(t *testing.T) {
		database, _, callerPath, relOld := setup(t)
		changed, err := database.cleaner.UpdateReferences(t.Context(), database, relOld, longNew)
		require.NoError(t, err)
		require.Len(t, changed, 1)
		assert.Equal(t, callerPath, changed[0])

		content, err := os.ReadFile(callerPath)
		require.NoError(t, err)
		assert.Contains(t, string(content), longNew)
		assert.NotContains(t, string(content), relOld)
	})
	t.Run("rewrites the references", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"utils/helper.go": "package utils\nfunc Helper() {}", "main.go": "package main\n// see utils/helper.go\nfunc main() {}"})
		database := dbOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		changed, err := database.cleaner.UpdateReferences(t.Context(), database, "utils/helper.go", "lib/helper.go")
		require.NoError(t, err)
		assert.Equal(t, []string{"main.go"}, changed)
		assert.Contains(t, readStore(t, st, "main.go"), "see lib/helper.go")
	})
	t.Run("DoesNotCreateNewPath", func(t *testing.T) {
		database, tempDir, _, relOld := setup(t)
		_, err := database.cleaner.UpdateReferences(t.Context(), database, relOld, longNew)
		require.NoError(t, err)
		_, statErr := os.Stat(filepath.Join(tempDir, filepath.FromSlash(longNew)))
		assert.True(t, os.IsNotExist(statErr))
	})
}

func newPurgeFixture(t *testing.T) *DB {
	t.Helper()
	database, err := New(nil)
	require.NoError(t, err)
	database.nodes = map[string][]*model.Node{
		"Helper": {
			{Type: "func", Name: "Helper", FilePath: "pkg/a/a.go"},
			{Type: "func", Name: "Helper", FilePath: "pkg/b/b.go"},
		},
		"Main": {{
			Type: "func", Name: "Main", FilePath: "pkg/a/a.go",
			Children: []*model.Node{{Type: "variable", Name: "x", FilePath: "pkg/a/a.go", Scope: "Main"}},
		}},
		"Other": {{Type: "func", Name: "Other", FilePath: "cmd/o.go"}},
	}
	database.varIndex = map[string][]*model.Node{
		"x": {{Type: "variable", Name: "x", FilePath: "pkg/a/a.go", Scope: "Main"}},
	}
	database.edges = []*model.Edge{
		{Source: "Main", Target: "Helper", Type: "calls"},
		{Source: "Helper", Target: "Other", Type: "calls"},
		{Source: "Other", Target: "Helper", Type: "calls"},
	}
	database.imports = map[string][]model.Import{
		"pkg/a/a.go": {{Alias: "fmt", Path: "fmt"}},
		"pkg/b/b.go": {{Alias: "os", Path: "os"}},
		"cmd/o.go":   {{Alias: "io", Path: "io"}},
	}
	return database
}

func TestCleaner_purgeWhere(t *testing.T) {
	t.Run("RemovesMatchingNodesAndKeepsSameNamedSurvivors", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.purgeWhere(database, func(n *model.Node) bool { return n.FilePath == "pkg/a/a.go" })

		require.Len(t, database.nodes["Helper"], 1)
		assert.Equal(t, "pkg/b/b.go", database.nodes["Helper"][0].FilePath)
		assert.NotContains(t, database.nodes, "Main")
		assert.Contains(t, database.nodes, "Other")
	})
	t.Run("DropsOnlyEdgesWhoseSourceIsFullyGone", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.purgeWhere(database, func(n *model.Node) bool { return n.FilePath == "pkg/a/a.go" })

		var sources []string
		for _, e := range database.edges {
			sources = append(sources, e.Source)
		}
		assert.ElementsMatch(t, []string{"Helper", "Other"}, sources, "Main is gone, the still-live Helper keeps its edges")
	})
	t.Run("CleansTheVariableIndexOfRemovedScopes", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.purgeWhere(database, func(n *model.Node) bool { return n.FilePath == "pkg/a/a.go" })
		assert.NotContains(t, database.varIndex, "x")
	})
	t.Run("NothingMatchingChangesNothing", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.purgeWhere(database, func(n *model.Node) bool { return false })
		assert.Len(t, database.nodes, 3)
		assert.Len(t, database.edges, 3)
		assert.Contains(t, database.varIndex, "x")
	})
}

func TestCleaner_PurgeTree(t *testing.T) {
	t.Run("RemovesEveryNodeAndImportUnderTheDirectory", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.PurgeTree(database, "pkg")

		assert.NotContains(t, database.nodes, "Helper")
		assert.NotContains(t, database.nodes, "Main")
		assert.Contains(t, database.nodes, "Other")
		assert.Equal(t, map[string][]model.Import{"cmd/o.go": {{Alias: "io", Path: "io"}}}, database.imports)
	})
	t.Run("UnrelatedDirectoryChangesNothing", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.PurgeTree(database, "vendor")
		assert.Len(t, database.nodes, 3)
		assert.Len(t, database.imports, 3)
	})
	t.Run("a folder whose name starts the same is not inside", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.PurgeTree(database, "pk")
		assert.Len(t, database.nodes, 3)
	})
}

func TestReplacePairs(t *testing.T) {
	tests := []struct {
		name    string
		content string
		pairs   []refPair
		want    string
	}{
		{"NoPairsLeavesContent", "a/b.go", nil, "a/b.go"},
		{"ReplacesEveryOccurrence", "x a/b.go y a/b.go", []refPair{{"a/b.go", "c/d.go"}}, "x c/d.go y c/d.go"},
		{"FirstPairWinsAtAPosition", "a/b.go", []refPair{{"a/b.go", "c/d.go"}, {"a/b", "c/d"}}, "c/d.go"},
		{"NeverRematchesInsideItsOwnOutput", "h", []refPair{{"h", "hh"}}, "hh"},
		{"MultiBytePassesThrough", "ü a/b ü", []refPair{{"a/b", "c/d"}}, "ü c/d ü"},
		{"EmptyContent", "", []refPair{{"a", "b"}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, replacePairs(tt.content, tt.pairs))
		})
	}
}

func TestCleaner_purgeNames(t *testing.T) {
	t.Run("only the given names are looked at", func(t *testing.T) {
		database := newPurgeFixture(t)
		all := func(*model.Node) bool { return true }
		database.cleaner.purgeNames(database, []string{"Main"}, all)

		assert.NotContains(t, database.nodes, "Main")
		assert.Len(t, database.nodes["Helper"], 2, "Helper was not named, so it stays")
		assert.NotContains(t, database.varIndex, "x", "the variables of a removed scope go too")
		for _, e := range database.edges {
			assert.NotEqual(t, "Main", e.Source)
		}
	})
	t.Run("a name already gone drops its edges", func(t *testing.T) {
		database := newPurgeFixture(t)
		delete(database.nodes, "Other")
		database.cleaner.purgeNames(database, []string{"Other"}, func(*model.Node) bool { return true })
		for _, e := range database.edges {
			assert.NotEqual(t, "Other", e.Source)
		}
		assert.Len(t, database.edges, 2)
	})
	t.Run("nothing matching keeps nodes and edges", func(t *testing.T) {
		database := newPurgeFixture(t)
		database.cleaner.purgeNames(database, []string{"Helper", "Main"}, func(*model.Node) bool { return false })
		assert.Len(t, database.nodes, 3)
		assert.Len(t, database.edges, 3)
	})
}
