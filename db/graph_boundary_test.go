package db

import (
	"os"
	"path/filepath"
	"testing"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scopeOf rebuilds the child set and owner function Graph hands graphBoundary.
func scopeOf(t *testing.T, database *DB, root, level string) (map[string]bool, func(string) string) {
	t.Helper()
	children, err := database.graphChildren(t.Context(), root, level)
	require.NoError(t, err)
	childSet := map[string]bool{}
	for _, c := range children {
		childSet[c] = true
	}
	return childSet, func(path string) string {
		if id := graphOwner(root, level, path); childSet[id] {
			return id
		}
		return ""
	}
}

func TestDB_graphBoundary(t *testing.T) {
	database := setupGraphFixture(t)

	t.Run("TopLevelViewHasNoOutside", func(t *testing.T) {
		childSet, owner := scopeOf(t, database, ".", "dir")
		nodes, edges := database.graphBoundary(t.Context(), ".", "dir", childSet, owner)
		assert.Empty(t, nodes)
		assert.Empty(t, edges)
	})
	t.Run("ACallerOutsideTheScopeBecomesAnExternalNodeAndEdge", func(t *testing.T) {
		childSet, owner := scopeOf(t, database, "internal", "dir")
		nodes, edges := database.graphBoundary(t.Context(), "internal", "dir", childSet, owner)

		require.Len(t, nodes, 1)
		assert.Equal(t, "cmd", nodes[0].ID, "named by its top-level directory so it opens as an ordinary scope")
		assert.True(t, model.NodeExternal(nodes[0]))
		assert.Zero(t, model.NodeWeight(nodes[0]))

		require.Len(t, edges, 1)
		assert.Equal(t, "cmd", edges[0].From)
		assert.Equal(t, "internal/util", edges[0].To)
		assert.False(t, model.EdgeApproximate(edges[0]))
		assert.Equal(t, 1, model.EdgeWeight(edges[0]))
	})
	t.Run("ACalleeOutsideTheScopeIsAnOutgoingEdge", func(t *testing.T) {
		childSet, owner := scopeOf(t, database, "cmd", "file")
		nodes, edges := database.graphBoundary(t.Context(), "cmd", "file", childSet, owner)

		var names []string
		for _, n := range nodes {
			names = append(names, n.ID)
			assert.True(t, model.NodeExternal(n))
		}
		assert.Contains(t, names, "internal")
		for _, e := range edges {
			assert.Equal(t, "cmd/app.go", e.From)
		}
		assert.NotEmpty(t, edges)
	})
	t.Run("AmbiguousTargetsAreApproximateAndNeverExternalStdlib", func(t *testing.T) {
		childSet, owner := scopeOf(t, database, "cmd", "file")
		_, edges := database.graphBoundary(t.Context(), "cmd", "file", childSet, owner)
		approx := map[string]bool{}
		for _, e := range edges {
			approx[e.To] = model.EdgeApproximate(e)
			assert.NotEqual(t, "fmt", e.To)
		}
		assert.True(t, approx["pkgx"])
		assert.True(t, approx["pkgy"])
		assert.False(t, approx["internal"])
	})
	t.Run("OutputIsSorted", func(t *testing.T) {
		childSet, owner := scopeOf(t, database, "cmd", "file")
		nodes, edges := database.graphBoundary(t.Context(), "cmd", "file", childSet, owner)
		var ids []string
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
		assert.IsIncreasing(t, ids)
		var keys []string
		for _, e := range edges {
			keys = append(keys, e.From+"->"+e.To)
		}
		assert.IsIncreasing(t, keys)
	})
	t.Run("ScopeWithoutCrossingCallsHasNoBoundary", func(t *testing.T) {
		require.NoError(t, os.MkdirAll("lonely", 0755))
		require.NoError(t, os.WriteFile(filepath.Join("lonely", "x.go"), []byte("package lonely\n"), 0644))
		childSet, owner := scopeOf(t, database, "lonely", "file")
		nodes, edges := database.graphBoundary(t.Context(), "lonely", "file", childSet, owner)
		assert.Empty(t, nodes)
		assert.Empty(t, edges)
	})
	t.Run("DatabaseWithoutEdgesHasNoBoundary", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0755))
		empty := dbOn(t, folderStore(t, dir))
		childSet, owner := scopeOf(t, empty, "a", "dir")
		var nodes []gwmodel.Node
		var edges []gwmodel.Edge
		nodes, edges = empty.graphBoundary(t.Context(), "a", "dir", childSet, owner)
		assert.Empty(t, nodes)
		assert.Empty(t, edges)
	})
}
