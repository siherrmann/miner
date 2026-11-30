package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/model"
)

// embedded is project with the folder docs read as documents at level embed,
// indexed again: its atoms wait for vectors.
func embedded(t *testing.T) *Miner {
	t.Helper()
	m := project(t)
	_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "embed", Pipeline: "knowledge"})
	require.NoError(t, err)
	_, err = m.Index(t.Context(), &model.Index{}, nil)
	require.NoError(t, err)
	return m
}

// vectorsOf are vectors of width 3 for atoms.
func vectorsOf(atoms []model.Atom) []model.Vector {
	out := make([]model.Vector, len(atoms))
	for i, a := range atoms {
		out[i] = model.Vector{Hash: a.Hash, Values: []float32{1, float32(i), 0}}
	}
	return out
}

func TestMiner_CreateVector(t *testing.T) {
	m := embedded(t)
	pending, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake"})
	require.NoError(t, err)
	require.NotEmpty(t, pending)
	t.Run("stores the vectors, none is pending after", func(t *testing.T) {
		n, err := m.CreateVector(t.Context(), "fake", vectorsOf(pending))
		require.NoError(t, err)
		assert.Equal(t, len(pending), n)
		left, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake"})
		require.NoError(t, err)
		assert.Empty(t, left)
	})
	t.Run("another embedder is refused", func(t *testing.T) {
		_, err := m.CreateVector(t.Context(), "other", vectorsOf(pending))
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("a vector without values is invalid", func(t *testing.T) {
		_, err := m.CreateVector(t.Context(), "fake", []model.Vector{{Hash: "h"}})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteVector(t *testing.T) {
	m := embedded(t)
	pending, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake"})
	require.NoError(t, err)
	_, err = m.CreateVector(t.Context(), "fake", vectorsOf(pending))
	require.NoError(t, err)
	t.Run("keep drops the others", func(t *testing.T) {
		n, err := m.DeleteVector(t.Context(), model.VectorFilter{Keep: []string{pending[0].Hash}})
		require.NoError(t, err)
		assert.Equal(t, len(pending)-1, n)
	})
	t.Run("no keep drops every vector and the signature", func(t *testing.T) {
		n, err := m.DeleteVector(t.Context(), model.VectorFilter{})
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		_, err = m.GetVector(t.Context())
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestMiner_GetVector(t *testing.T) {
	m := embedded(t)
	t.Run("none stored is not found", func(t *testing.T) {
		_, err := m.GetVector(t.Context())
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("the signature and the dimension", func(t *testing.T) {
		pending, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake"})
		require.NoError(t, err)
		_, err = m.CreateVector(t.Context(), "fake", vectorsOf(pending))
		require.NoError(t, err)
		info, err := m.GetVector(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "fake", info.Sig)
		assert.Equal(t, 3, info.Dim)
	})
}

func TestMiner_ListVector(t *testing.T) {
	m := embedded(t)
	t.Run("the atoms of the folders at level embed with their text", func(t *testing.T) {
		got, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake"})
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Equal(t, "docs/a.md", got[0].Path)
		assert.NotEmpty(t, got[0].Text)
	})
	t.Run("a limit caps the list", func(t *testing.T) {
		got, err := m.ListVector(t.Context(), model.VectorFilter{Sig: "fake", Limit: 1})
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})
	t.Run("no signature is invalid", func(t *testing.T) {
		_, err := m.ListVector(t.Context(), model.VectorFilter{})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}
