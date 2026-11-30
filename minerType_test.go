package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_UpdateType(t *testing.T) {
	m := project(t)
	t.Run("replaces the declaration", func(t *testing.T) {
		_, err := m.UpdateType(t.Context(), &model.Type{Ref: "Box", Source: "// Box holds two numbers.\ntype Box struct{ N, M int }"})
		require.NoError(t, err)
		assert.Contains(t, read(t, m, "main.go"), "N, M int")
	})
	t.Run("no ref is invalid", func(t *testing.T) {
		_, err := m.UpdateType(t.Context(), &model.Type{Source: "type X int"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteType(t *testing.T) {
	m := project(t)
	t.Run("removes the type", func(t *testing.T) {
		node, err := m.DeleteType(t.Context(), "Getter")
		require.NoError(t, err)
		assert.Equal(t, "Getter", node.Name)
		assert.NotContains(t, read(t, m, "lib/lib.go"), "Getter")
	})
}

func TestMiner_GetType(t *testing.T) {
	m := project(t)
	t.Run("the declaration and its source", func(t *testing.T) {
		ty, err := m.GetType(t.Context(), "Box")
		require.NoError(t, err)
		assert.Contains(t, ty.Source, "type Box struct")
	})
	t.Run("a function is refused", func(t *testing.T) {
		_, err := m.GetType(t.Context(), "Run")
		assert.Error(t, err)
	})
}

func TestMiner_ListType(t *testing.T) {
	m := project(t)
	t.Run("the names of the types", func(t *testing.T) {
		names, err := m.ListType(t.Context())
		require.NoError(t, err)
		assert.Contains(t, names, "Box")
		assert.Contains(t, names, "Getter", "an interface is a type")
		assert.NotContains(t, names, "Run")
	})
}

func TestMiner_MoveType(t *testing.T) {
	m := project(t)
	t.Run("moves the type into the file", func(t *testing.T) {
		got, err := m.MoveType(t.Context(), "Getter", "main.go", 2)
		require.NoError(t, err)
		assert.Equal(t, "main.go", got.Node.FilePath, "at its new place")
		assert.Contains(t, read(t, m, "main.go"), "type Getter interface")
	})
}

func TestMiner_ListMethod(t *testing.T) {
	m := project(t)
	t.Run("the methods of the type", func(t *testing.T) {
		got, err := m.ListMethod(t.Context(), "Box")
		require.NoError(t, err)
		require.Len(t, got.Methods, 1)
		assert.Equal(t, "Get", got.Methods[0].Name)
	})
}
