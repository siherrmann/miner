package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

func TestMiner_UpdateFunction(t *testing.T) {
	m := project(t)
	t.Run("replaces the declaration and returns it as it was", func(t *testing.T) {
		f, err := m.UpdateFunction(t.Context(), &model.Function{Ref: "Helper", Source: "// Helper helps more.\nfunc Helper() int { return 2 }"})
		require.NoError(t, err)
		assert.Equal(t, "Helper", f.Node.Name)
		assert.Contains(t, read(t, m, "lib/lib.go"), "return 2")
	})
	t.Run("no source is invalid", func(t *testing.T) {
		_, err := m.UpdateFunction(t.Context(), &model.Function{Ref: "Helper"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a type is refused", func(t *testing.T) {
		_, err := m.UpdateFunction(t.Context(), &model.Function{Ref: "Box", Source: "func Box() {}"})
		var mismatch *db.KindMismatchError
		assert.ErrorAs(t, err, &mismatch)
	})
}

func TestMiner_DeleteFunction(t *testing.T) {
	m := project(t)
	t.Run("removes the function and returns it", func(t *testing.T) {
		node, err := m.DeleteFunction(t.Context(), "Helper")
		require.NoError(t, err)
		assert.Equal(t, "Helper", node.Name)
		assert.NotContains(t, read(t, m, "lib/lib.go"), "func Helper")
	})
}

func TestMiner_GetFunction(t *testing.T) {
	m := project(t)
	t.Run("the declaration and its source", func(t *testing.T) {
		f, err := m.GetFunction(t.Context(), "Run")
		require.NoError(t, err)
		assert.Equal(t, "main.go", f.Node.FilePath)
		assert.Contains(t, f.Source, "func Run() int")
	})
	t.Run("an unknown name is an error", func(t *testing.T) {
		_, err := m.GetFunction(t.Context(), "Nope")
		assert.Error(t, err)
	})
}

func TestMiner_ListFunction(t *testing.T) {
	m := project(t)
	t.Run("the names of the functions and methods", func(t *testing.T) {
		names, err := m.ListFunction(t.Context())
		require.NoError(t, err)
		assert.Subset(t, names, []string{"Run", "Helper", "main", "Get"})
		assert.NotContains(t, names, "Box")
	})
}

func TestMiner_MoveFunction(t *testing.T) {
	m := project(t)
	t.Run("moves the function into the file", func(t *testing.T) {
		f, err := m.MoveFunction(t.Context(), "Run", "lib/lib.go", 1)
		require.NoError(t, err)
		assert.Equal(t, "Run", f.Node.Name)
		assert.Equal(t, "lib/lib.go", f.Node.FilePath, "at its new place")
		assert.Contains(t, read(t, m, "lib/lib.go"), "func Run() int")
		assert.NotContains(t, read(t, m, "main.go"), "func Run() int")
	})
}
