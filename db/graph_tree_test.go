package db

import (
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_GetTree(t *testing.T) {
	fixture := func(t *testing.T) *DB {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core/agent", "Loop;\nsecond line.", DescriptorOptions{})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "cmd/main.go", "Entry.", DescriptorOptions{Kind: model.KindFile})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "cmd/main.go:main", "Starts it.", DescriptorOptions{Kind: model.KindFunc})
		require.NoError(t, err)
		return database
	}
	t.Run("FullTree", func(t *testing.T) {
		g, err := fixture(t).GetTree(t.Context(), ".", 2, true)
		require.NoError(t, err)
		byID := map[string]string{}
		parent := map[string]string{}
		status := map[string]string{}
		desc := map[string]string{}
		for _, n := range g.Nodes {
			byID[n.ID] = model.NodeKind(n)
			parent[n.ID] = n.Attributes[model.AttrParent]
			status[n.ID] = n.Attributes[model.AttrStatus]
			desc[n.ID] = n.Description
		}
		assert.Equal(t, model.KindDir, byID["."])
		assert.Equal(t, ".", parent["core"])
		assert.Equal(t, "core", parent["core/agent"])
		assert.Equal(t, "core/agent/run.go", parent["core/agent/run.go:Run"])
		assert.Equal(t, "Loop;\nsecond line.", desc["core/agent"])
		assert.Equal(t, "Run drives one turn.\nIt plans and acts.", desc["core/agent/run.go:Run"])
		assert.Equal(t, model.StatusPlanned, status["cmd"], "an ancestor that exists only in the plan")
		assert.Equal(t, "cmd", parent["cmd/main.go"])
		assert.Equal(t, model.StatusPlanned, status["cmd/main.go:main"])
	})
	t.Run("DepthZeroStopsAtTopLevel", func(t *testing.T) {
		shallow, err := fixture(t).GetTree(t.Context(), ".", 0, false)
		require.NoError(t, err)
		for _, n := range shallow.Nodes {
			assert.NotContains(t, n.ID, "core/agent", "depth 0 stops at the top level")
		}
	})
	t.Run("SubRootHasNoParent", func(t *testing.T) {
		sub, err := fixture(t).GetTree(t.Context(), "core", -1, false)
		require.NoError(t, err)
		require.NotEmpty(t, sub.Nodes)
		assert.Equal(t, "core", sub.Nodes[0].ID)
		assert.Empty(t, sub.Nodes[0].Attributes[model.AttrParent])
	})
}
