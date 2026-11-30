package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_ListAtom(t *testing.T) {
	m := embedded(t)
	t.Run("the atoms under the prefix", func(t *testing.T) {
		got, err := m.ListAtom(t.Context(), model.AtomFilter{Prefix: "docs"})
		require.NoError(t, err)
		require.NotEmpty(t, got)
		for _, a := range got {
			assert.Equal(t, "docs/a.md", a.Path)
		}
	})
	t.Run("a limit pages the list", func(t *testing.T) {
		got, err := m.ListAtom(t.Context(), model.AtomFilter{Prefix: "docs", Limit: 1})
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})
	t.Run("a negative limit is invalid", func(t *testing.T) {
		_, err := m.ListAtom(t.Context(), model.AtomFilter{Limit: -1})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_ListUnit(t *testing.T) {
	m := embedded(t)
	atoms, err := m.ListAtom(t.Context(), model.AtomFilter{Prefix: "docs"})
	require.NoError(t, err)
	require.NotEmpty(t, atoms)
	t.Run("the unit a reader is shown for the atom", func(t *testing.T) {
		got, err := m.ListUnit(t.Context(), model.UnitFilter{Hashes: []string{atoms[0].Hash}, Paths: []string{atoms[0].Path}})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "docs/a.md", got[0].Path)
		assert.NotEmpty(t, got[0].Text)
	})
	t.Run("hashes and paths of different lengths are invalid", func(t *testing.T) {
		_, err := m.ListUnit(t.Context(), model.UnitFilter{Hashes: []string{"a", "b"}, Paths: []string{"x"}})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}
