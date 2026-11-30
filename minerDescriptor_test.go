package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

func TestMiner_CreateDescriptor(t *testing.T) {
	m := project(t)
	t.Run("records the descriptor of a folder", func(t *testing.T) {
		d, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Text: "The library."})
		require.NoError(t, err)
		assert.Equal(t, &model.Descriptor{Path: "lib", Kind: model.KindDir, Text: "The library.", Status: model.StatusOK, Source: "store"}, d)
	})
	t.Run("a path that is not there is planned", func(t *testing.T) {
		d, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "web", Kind: "dir", Text: "The web layer."})
		require.NoError(t, err)
		assert.Equal(t, model.StatusPlanned, d.Status)
	})
	t.Run("a path that has one is refused", func(t *testing.T) {
		_, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Text: "Again."})
		assert.ErrorIs(t, err, model.ErrExists)
		assert.ErrorContains(t, err, "update descriptor lib")
	})
	t.Run("no text is invalid", func(t *testing.T) {
		_, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "docs"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateDescriptor(t *testing.T) {
	m := project(t)
	t.Run("rewords the descriptor", func(t *testing.T) {
		d, err := m.UpdateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Text: "The helpers."})
		require.NoError(t, err)
		assert.Equal(t, "The helpers.", d.Text)
	})
	t.Run("confirm keeps a stale descriptor", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Path: "lib/more.go", Content: "package lib\n"})
		require.NoError(t, err)
		stale, err := m.GetDescriptor(t.Context(), "lib")
		require.NoError(t, err)
		require.Equal(t, model.StatusStale, stale.Status)
		d, err := m.UpdateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Confirm: true})
		require.NoError(t, err)
		assert.Equal(t, model.StatusOK, d.Status)
		assert.Equal(t, "The helpers.", d.Text)
	})
	t.Run("neither text nor confirm is invalid", func(t *testing.T) {
		_, err := m.UpdateDescriptor(t.Context(), &model.Descriptor{Path: "lib"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteDescriptor(t *testing.T) {
	m := project(t)
	_, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Text: "The library."})
	require.NoError(t, err)
	t.Run("forgets it", func(t *testing.T) {
		n, err := m.DeleteDescriptor(t.Context(), "lib")
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		d, err := m.GetDescriptor(t.Context(), "lib")
		require.NoError(t, err)
		assert.Equal(t, model.StatusMissing, d.Status)
	})
	t.Run("one that is not there is not found", func(t *testing.T) {
		_, err := m.DeleteDescriptor(t.Context(), "lib")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestMiner_GetDescriptor(t *testing.T) {
	m := project(t)
	t.Run("a doc comment is the descriptor of a symbol", func(t *testing.T) {
		d, err := m.GetDescriptor(t.Context(), "lib/lib.go:Helper")
		require.NoError(t, err)
		assert.Equal(t, "Helper helps.", d.Text)
		assert.Equal(t, "comment", d.Source)
	})
	t.Run("a path without one is missing", func(t *testing.T) {
		d, err := m.GetDescriptor(t.Context(), "docs")
		require.NoError(t, err)
		assert.Equal(t, model.StatusMissing, d.Status)
	})
}

func TestMiner_ListDescriptor(t *testing.T) {
	m := project(t)
	_, err := m.CreateDescriptor(t.Context(), &model.Descriptor{Path: "lib", Text: "The library."})
	require.NoError(t, err)
	t.Run("the filter keeps the kinds and statuses asked for", func(t *testing.T) {
		got, err := m.ListDescriptor(t.Context(), model.DescriptorFilter{Kinds: []string{"dir"}, Statuses: []string{"ok"}})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "lib", got[0].Path)
	})
	t.Run("an unknown kind is invalid", func(t *testing.T) {
		_, err := m.ListDescriptor(t.Context(), model.DescriptorFilter{Kinds: []string{"module"}})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestDescriptorOf(t *testing.T) {
	t.Run("keeps every field", func(t *testing.T) {
		d := db.Described{Path: "a", Kind: "dir", Text: "A.", Status: "ok", Source: "store"}
		assert.Equal(t, &model.Descriptor{Path: "a", Kind: "dir", Text: "A.", Status: "ok", Source: "store"}, descriptorOf(d))
	})
}
