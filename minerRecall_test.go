package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/model"
)

func TestMiner_UpdateRecall(t *testing.T) {
	m := topics(t)
	t.Run("configures the signature and the scope and reports what is missing", func(t *testing.T) {
		r, err := m.UpdateRecall(t.Context(), &model.Recall{Sig: "other", Scope: model.RowFilter{Prefix: "topics", NoTests: true}})
		require.NoError(t, err)
		assert.Equal(t, "other", r.Sig)
		assert.Equal(t, model.RowFilter{Prefix: "topics", NoTests: true}, r.Scope)
		assert.Equal(t, 8, r.MissingRows)
		assert.True(t, r.MissingBackground)
		assert.Equal(t, recall.Background, r.Background, "the question to read while the background is missing")
	})
	t.Run("no signature is invalid", func(t *testing.T) {
		_, err := m.UpdateRecall(t.Context(), &model.Recall{})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_GetRecall(t *testing.T) {
	t.Run("nothing configured is not found", func(t *testing.T) {
		_, err := open(t, newStore(t)).GetRecall(t.Context())
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("the cloud is current after the index built it", func(t *testing.T) {
		m := topics(t)
		handRows(t, m)
		_, err := m.Index(t.Context(), &model.Index{}, nil)
		require.NoError(t, err)
		r, err := m.GetRecall(t.Context())
		require.NoError(t, err)
		assert.Equal(t, &model.Recall{Sig: rowSig, Atoms: 8, Built: true, Current: true}, r)
	})
}

func TestMiner_CreateBackground(t *testing.T) {
	m := topics(t)
	t.Run("the background rows are no longer pending", func(t *testing.T) {
		b, err := m.CreateBackground(t.Context(), &model.Background{Sig: rowSig, Tokens: []int32{9}, Rows: []float32{0.5, 0.5, 0.5, 0.5}})
		require.NoError(t, err)
		assert.False(t, b.Pending)
	})
	t.Run("no rows are invalid", func(t *testing.T) {
		_, err := m.CreateBackground(t.Context(), &model.Background{Sig: rowSig, Tokens: []int32{9}})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_GetBackground(t *testing.T) {
	m := topics(t)
	t.Run("pending before they are handed in", func(t *testing.T) {
		b, err := m.GetBackground(t.Context(), rowSig)
		require.NoError(t, err)
		assert.True(t, b.Pending)
		assert.Equal(t, recall.Background, b.Question)
	})
}
