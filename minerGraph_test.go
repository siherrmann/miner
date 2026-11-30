package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_GetGraph(t *testing.T) {
	m := project(t)
	t.Run("the symbols of a file", func(t *testing.T) {
		g, err := m.GetGraph(t.Context(), model.GraphFilter{Root: "lib/lib.go", Level: "symbol"})
		require.NoError(t, err)
		assert.NotEmpty(t, g.Nodes)
	})
	t.Run("an unknown level is invalid", func(t *testing.T) {
		_, err := m.GetGraph(t.Context(), model.GraphFilter{Level: "module"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_GetTree(t *testing.T) {
	m := project(t)
	t.Run("the folders and files below the root", func(t *testing.T) {
		g, err := m.GetTree(t.Context(), model.TreeFilter{Depth: -1})
		require.NoError(t, err)
		var ids []string
		for _, n := range g.Nodes {
			ids = append(ids, n.ID)
		}
		assert.Contains(t, ids, "lib/lib.go")
	})
}
