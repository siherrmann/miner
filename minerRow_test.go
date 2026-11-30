package miner

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/model"
)

// rowSig is the signature of the token rows of the tests.
const rowSig = "fake-rows"

// topicRow is a row of width 4 that points at topic i (of 4).
func topicRow(i int) []float32 {
	r := []float32{0.1, 0.1, 0.1, 0.1}
	r[i%4] = 1
	return r
}

// topics is a Miner whose scope topics holds 8 atoms about 4 topics, the
// curve selection configured on rowSig; no rows are handed in yet.
func topics(t *testing.T) *Miner {
	t.Helper()
	m := open(t, newStore(t))
	d := model.Doc{Scope: "topics", Origin: "notes"}
	for i := range 8 {
		d.Atoms = append(d.Atoms, model.DocAtom{Text: fmt.Sprintf("Topic %d, atom %d: the stage reads block %d.", i%4, i, i)})
	}
	_, err := m.CreateDoc(t.Context(), &d)
	require.NoError(t, err)
	_, err = m.UpdateRecall(t.Context(), &model.Recall{Sig: rowSig})
	require.NoError(t, err)
	return m
}

// rowsOf are three rows near its topic for every atom.
func rowsOf(t *testing.T, atoms []model.RowAtom) []model.Row {
	t.Helper()
	var out []model.Row
	for _, a := range atoms {
		var topic, n int
		_, err := fmt.Sscanf(a.Text, "Topic %d, atom %d", &topic, &n)
		require.NoError(t, err)
		r := model.Row{Hash: a.Hash, Head: a.Head, Tokens: []int32{1, 2, 3}}
		for k := range 3 {
			row := topicRow(topic)
			row[(topic+1)%4] += 0.05 * float32(n+k)
			r.Rows = append(r.Rows, row...)
		}
		out = append(out, r)
	}
	return out
}

// handRows hands in the rows of every pending atom and the background rows.
func handRows(t *testing.T, m *Miner) {
	t.Helper()
	pending, err := m.ListRow(t.Context(), model.RowFilter{Sig: rowSig, Pending: true})
	require.NoError(t, err)
	_, err = m.CreateRow(t.Context(), rowSig, rowsOf(t, pending))
	require.NoError(t, err)
	_, err = m.CreateBackground(t.Context(), &model.Background{Sig: rowSig, Tokens: []int32{9}, Rows: []float32{0.5, 0.5, 0.5, 0.5}})
	require.NoError(t, err)
}

func TestMiner_CreateRow(t *testing.T) {
	m := topics(t)
	pending, err := m.ListRow(t.Context(), model.RowFilter{Sig: rowSig, Pending: true})
	require.NoError(t, err)
	require.Len(t, pending, 8)
	t.Run("stores the rows, none is pending after", func(t *testing.T) {
		n, err := m.CreateRow(t.Context(), rowSig, rowsOf(t, pending))
		require.NoError(t, err)
		assert.Equal(t, 8, n)
		left, err := m.ListRow(t.Context(), model.RowFilter{Sig: rowSig, Pending: true})
		require.NoError(t, err)
		assert.Empty(t, left)
	})
	t.Run("a row without tokens is invalid", func(t *testing.T) {
		_, err := m.CreateRow(t.Context(), rowSig, []model.Row{{Hash: "h", Rows: []float32{1}}})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("no signature is invalid", func(t *testing.T) {
		_, err := m.CreateRow(t.Context(), "", nil)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_ListRow(t *testing.T) {
	m := topics(t)
	t.Run("every atom of the scope, with or without rows", func(t *testing.T) {
		got, err := m.ListRow(t.Context(), model.RowFilter{})
		require.NoError(t, err)
		assert.Len(t, got, 8)
	})
	t.Run("pending without a signature is invalid", func(t *testing.T) {
		_, err := m.ListRow(t.Context(), model.RowFilter{Pending: true})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_OpenRow(t *testing.T) {
	m := topics(t)
	t.Run("atoms without rows are reported", func(t *testing.T) {
		_, err := m.OpenRow(t.Context(), model.RowFilter{Sig: rowSig})
		var missing *feed.MissingRowsError
		require.True(t, errors.As(err, &missing))
		assert.Equal(t, 8, missing.Missing)
	})
	t.Run("maps the rows of every atom", func(t *testing.T) {
		handRows(t, m)
		v, err := m.OpenRow(t.Context(), model.RowFilter{Sig: rowSig})
		require.NoError(t, err)
		defer func() { assert.NoError(t, v.Close()) }()
		assert.Len(t, v.Atoms, 8)
		assert.Equal(t, 4, v.D)
		assert.Equal(t, 24, v.N)
	})
}
