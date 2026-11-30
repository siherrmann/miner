package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_GetBlacklist(t *testing.T) {
	m := project(t)
	t.Run("the data folder is protected", func(t *testing.T) {
		got, err := m.GetBlacklist(t.Context(), ".miner/index.gob.index")
		require.NoError(t, err)
		assert.True(t, got.Blacklisted)
		assert.NotEmpty(t, got.Reason)
	})
	t.Run("a source file is not", func(t *testing.T) {
		got, err := m.GetBlacklist(t.Context(), "main.go")
		require.NoError(t, err)
		assert.Equal(t, &model.Blacklist{Path: "main.go"}, got)
	})
}

func TestMiner_ListBlacklist(t *testing.T) {
	t.Run("before index the built-in defaults", func(t *testing.T) {
		got, err := open(t, newStore(t)).ListBlacklist(t.Context())
		require.NoError(t, err)
		assert.NotEmpty(t, got.Patterns)
		assert.Equal(t, ".miner/blacklist", got.File)
		assert.False(t, got.Seeded)
	})
	t.Run("index seeds the file", func(t *testing.T) {
		got, err := project(t).ListBlacklist(t.Context())
		require.NoError(t, err)
		assert.True(t, got.Seeded)
	})
}

func TestMiner_GetStatus(t *testing.T) {
	t.Run("a new project is not indexed and has no history", func(t *testing.T) {
		got, err := open(t, newStore(t)).GetStatus(t.Context())
		require.NoError(t, err)
		assert.Equal(t, &model.Status{}, got)
	})
	t.Run("an indexed project without a change has no head, though index journaled its run", func(t *testing.T) {
		got, err := project(t).GetStatus(t.Context())
		require.NoError(t, err)
		assert.Equal(t, &model.Status{Indexed: true}, got)
	})
	t.Run("the head is the latest change, which get change shows", func(t *testing.T) {
		m := project(t)
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "x\n"})
		require.NoError(t, err)
		_, err = m.CreateMarker(t.Context(), &model.Marker{Name: "after"})
		require.NoError(t, err)
		got, err := m.GetStatus(t.Context())
		require.NoError(t, err)
		_, err = m.GetChange(t.Context(), got.Head)
		assert.NoError(t, err)
	})
	t.Run("an indexed project with a change", func(t *testing.T) {
		m := project(t)
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "x\n"})
		require.NoError(t, err)
		got, err := m.GetStatus(t.Context())
		require.NoError(t, err)
		assert.True(t, got.Indexed)
		assert.Positive(t, got.Head)
	})
}
