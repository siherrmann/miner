package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_CreateLine(t *testing.T) {
	m := project(t)
	t.Run("inserts after the line", func(t *testing.T) {
		_, err := m.CreateLine(t.Context(), &model.Line{Path: "README.md", After: 1, Text: "more"})
		require.NoError(t, err)
		assert.Equal(t, "# demo\nmore\n", read(t, m, "README.md"))
	})
	t.Run("no text is invalid", func(t *testing.T) {
		_, err := m.CreateLine(t.Context(), &model.Line{Path: "README.md"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateLine(t *testing.T) {
	m := project(t)
	t.Run("replaces the range", func(t *testing.T) {
		_, err := m.UpdateLine(t.Context(), &model.Line{Path: "README.md", Start: 1, End: 1, Text: "# other"})
		require.NoError(t, err)
		assert.Equal(t, "# other\n", read(t, m, "README.md"))
	})
	t.Run("an end before the start is invalid", func(t *testing.T) {
		_, err := m.UpdateLine(t.Context(), &model.Line{Path: "README.md", Start: 2, End: 1})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteLine(t *testing.T) {
	m := project(t)
	t.Run("removes the range", func(t *testing.T) {
		require.NoError(t, m.DeleteLine(t.Context(), "go.mod", 1, 1))
		assert.Empty(t, read(t, m, "go.mod"))
	})
	t.Run("line 0 is invalid", func(t *testing.T) {
		assert.ErrorIs(t, m.DeleteLine(t.Context(), "go.mod", 0, 1), model.ErrInvalid)
	})
}
