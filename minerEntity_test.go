package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/model"
)

// extracted is project with the folder docs read as documents at level ents,
// the extractor "ner" in use and indexed again: its atoms wait for entities.
func extracted(t *testing.T) *Miner {
	t.Helper()
	m := project(t)
	_, err := m.UpdateFolder(t.Context(), &model.Folder{Path: "docs", Level: "ents", Pipeline: "knowledge"})
	require.NoError(t, err)
	require.NoError(t, m.UpdateEntity(t.Context(), "ner"))
	_, err = m.Index(t.Context(), &model.Index{}, nil)
	require.NoError(t, err)
	return m
}

func TestMiner_CreateEntity(t *testing.T) {
	m := extracted(t)
	pending, err := m.ListEntity(t.Context(), model.EntityFilter{Sig: "ner"})
	require.NoError(t, err)
	require.NotEmpty(t, pending)
	t.Run("stores the entities, the next index takes them in", func(t *testing.T) {
		var items []model.Entity
		for _, a := range pending {
			items = append(items, model.Entity{Hash: a.Hash, Spans: []model.Span{{Start: 4, End: 10, Label: "person", Score: 0.9}}})
		}
		n, err := m.CreateEntity(t.Context(), "ner", items)
		require.NoError(t, err)
		assert.Equal(t, len(pending), n)
		_, err = m.Index(t.Context(), &model.Index{}, nil)
		require.NoError(t, err)
		left, err := m.ListEntity(t.Context(), model.EntityFilter{Sig: "ner"})
		require.NoError(t, err)
		assert.Empty(t, left)
	})
	t.Run("no signature is invalid", func(t *testing.T) {
		_, err := m.CreateEntity(t.Context(), "", nil)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateEntity(t *testing.T) {
	m := extracted(t)
	t.Run("another extractor makes the list refuse the old one", func(t *testing.T) {
		require.NoError(t, m.UpdateEntity(t.Context(), "other"))
		_, err := m.ListEntity(t.Context(), model.EntityFilter{Sig: "ner"})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
}

func TestMiner_GetEntity(t *testing.T) {
	t.Run("none in use is the grammars alone", func(t *testing.T) {
		sig, err := open(t, newStore(t)).GetEntity(t.Context())
		require.NoError(t, err)
		assert.Empty(t, sig)
	})
	t.Run("the extractor in use", func(t *testing.T) {
		sig, err := extracted(t).GetEntity(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "ner", sig)
	})
}

func TestMiner_ListEntity(t *testing.T) {
	m := extracted(t)
	t.Run("the atoms the extractor has not read", func(t *testing.T) {
		got, err := m.ListEntity(t.Context(), model.EntityFilter{Sig: "ner"})
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Equal(t, "docs/a.md", got[0].Path)
	})
	t.Run("no signature is invalid", func(t *testing.T) {
		_, err := m.ListEntity(t.Context(), model.EntityFilter{})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestSpansOf(t *testing.T) {
	t.Run("keeps every span", func(t *testing.T) {
		assert.Equal(t, []feed.Span{{Start: 1, End: 2, Label: "x", Score: 0.5}}, spansOf([]model.Span{{Start: 1, End: 2, Label: "x", Score: 0.5}}))
	})
	t.Run("nil stays nil and empty stays empty", func(t *testing.T) {
		assert.Nil(t, spansOf(nil))
		assert.Equal(t, []feed.Span{}, spansOf([]model.Span{}))
	})
}
