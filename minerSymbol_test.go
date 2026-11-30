package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_ListCaller(t *testing.T) {
	m := project(t)
	t.Run("the functions that call it", func(t *testing.T) {
		got, err := m.ListCaller(t.Context(), "Helper")
		require.NoError(t, err)
		require.NotEmpty(t, got.Callers)
		assert.Equal(t, "Run", got.Callers[0].Name)
	})
}

func TestMiner_ListCallee(t *testing.T) {
	m := project(t)
	t.Run("the functions it calls", func(t *testing.T) {
		got, err := m.ListCallee(t.Context(), "main")
		require.NoError(t, err)
		require.NotEmpty(t, got.Callees)
		assert.Equal(t, "Run", got.Callees[0].Name)
	})
}

func TestMiner_GetImplementation(t *testing.T) {
	m := project(t)
	t.Run("a type that has every method misses none", func(t *testing.T) {
		got, err := m.GetImplementation(t.Context(), "Getter", "Box")
		require.NoError(t, err)
		assert.Empty(t, got.Missing)
	})
	t.Run("an unknown interface is an error", func(t *testing.T) {
		_, err := m.GetImplementation(t.Context(), "Nope", "Box")
		assert.Error(t, err)
	})
}

func TestMiner_ListImplementation(t *testing.T) {
	m := project(t)
	t.Run("the types that fulfill the interface", func(t *testing.T) {
		got, err := m.ListImplementation(t.Context(), "Getter")
		require.NoError(t, err)
		assert.Contains(t, got.Types, "Box")
	})
}

func TestMiner_ListImport(t *testing.T) {
	m := project(t)
	t.Run("the imports of the file", func(t *testing.T) {
		got, err := m.ListImport(t.Context(), "main.go")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "demo/lib", got[0].Path)
	})
}

func TestMiner_ListImporter(t *testing.T) {
	m := project(t)
	t.Run("the files that import the package", func(t *testing.T) {
		got, err := m.ListImporter(t.Context(), "lib")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "main.go", got[0].FilePath)
	})
}

func TestMiner_ListSymbol(t *testing.T) {
	m := project(t)
	t.Run("the declarations of the file in source order", func(t *testing.T) {
		got, err := m.ListSymbol(t.Context(), "lib/lib.go")
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "Helper", got[0].Name)
		assert.Equal(t, "Getter", got[1].Name)
	})
}

func TestMiner_ListName(t *testing.T) {
	m := project(t)
	t.Run("the files of the project", func(t *testing.T) {
		got, err := m.ListName(t.Context(), model.NameFilter{Kind: "file"})
		require.NoError(t, err)
		assert.Contains(t, got, "lib/lib.go")
	})
	t.Run("every declared name", func(t *testing.T) {
		got, err := m.ListName(t.Context(), model.NameFilter{})
		require.NoError(t, err)
		assert.Subset(t, got, []string{"Run", "Box", "Helper", "Getter"})
	})
	t.Run("the names close to a name, closest first", func(t *testing.T) {
		got, err := m.ListName(t.Context(), model.NameFilter{Like: "helpr", Limit: 1})
		require.NoError(t, err)
		assert.Equal(t, []string{"Helper"}, got)
	})
	t.Run("the names close to a name without a limit", func(t *testing.T) {
		got, err := m.ListName(t.Context(), model.NameFilter{Like: "helpr"})
		require.NoError(t, err)
		assert.Contains(t, got, "Helper")
	})
	t.Run("a limit caps the list", func(t *testing.T) {
		got, err := m.ListName(t.Context(), model.NameFilter{Limit: 2})
		require.NoError(t, err)
		assert.Len(t, got, 2)
	})
}

func TestMiner_ListVariable(t *testing.T) {
	m := project(t)
	t.Run("the variables of the name", func(t *testing.T) {
		got, err := m.ListVariable(t.Context(), model.VariableFilter{Name: "x"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "lib/lib.go", got[0].FilePath)
	})
	t.Run("no name is invalid", func(t *testing.T) {
		_, err := m.ListVariable(t.Context(), model.VariableFilter{})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_ListUsage(t *testing.T) {
	m := project(t)
	t.Run("the lines of the function that use the variable", func(t *testing.T) {
		got, err := m.ListUsage(t.Context(), "x", "Helper")
		require.NoError(t, err)
		assert.Equal(t, []int{5, 6}, got)
	})
	t.Run("no variable is invalid", func(t *testing.T) {
		_, err := m.ListUsage(t.Context(), "", "Helper")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}
