package recall

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestStatus(t *testing.T) {
	c := newCorpus(t, newStore(t))

	t.Run("every row handed in and no cloud yet is not built", func(t *testing.T) {
		st, err := status(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		assert.Equal(t, State{Atoms: len(c.atoms)}, st)
	})

	t.Run("a built cloud is current", func(t *testing.T) {
		_, err := Build(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		st, err := status(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		assert.Equal(t, State{Atoms: len(c.atoms), Built: true, Current: true}, st)
	})

	t.Run("another scope has no cloud", func(t *testing.T) {
		st, err := status(ctx, c.ws, testSig, model.RowFilter{})
		require.NoError(t, err)
		assert.False(t, st.Built)
		assert.Positive(t, st.MissingRows, "the test file has no rows")
	})

	t.Run("another signature misses its rows and its background", func(t *testing.T) {
		st, err := status(ctx, c.ws, "other", testScope)
		require.NoError(t, err)
		assert.Equal(t, State{Atoms: len(c.atoms), MissingRows: len(c.atoms), MissingBackground: true}, st)
	})

	t.Run("an empty scope has no atoms", func(t *testing.T) {
		st, err := status(ctx, c.ws, testSig, model.RowFilter{Prefix: "nowhere"})
		require.NoError(t, err)
		assert.Equal(t, State{}, st)
	})

	t.Run("a new atom makes the cloud stale", func(t *testing.T) {
		_, err := c.ws.Put(ctx, "docs/4-linker.md", []byte(topicDoc("linker", 2)), "")
		require.NoError(t, err)
		index(t, c.ws)
		c.handRows(t)
		st, err := status(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		assert.True(t, st.Built)
		assert.False(t, st.Current)
		assert.Zero(t, st.MissingRows)
	})
}
