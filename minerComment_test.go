package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_UpdateComment(t *testing.T) {
	m := project(t)
	t.Run("writes the doc comment of a declaration", func(t *testing.T) {
		c, err := m.UpdateComment(t.Context(), &model.Comment{Ref: "Helper", Text: "Helper returns one."})
		require.NoError(t, err)
		assert.Equal(t, "Helper", c.Node.Name)
		assert.Contains(t, read(t, m, "lib/lib.go"), "// Helper returns one.\nfunc Helper()")
	})
	t.Run("a batch writes several of one file and reports the missing", func(t *testing.T) {
		c, err := m.UpdateComment(t.Context(), &model.Comment{Batch: true, Ref: "main.go", Text: "Run: Run runs it.\nNope: not there."})
		require.NoError(t, err)
		assert.Equal(t, []string{"Run"}, c.Done)
		assert.Equal(t, []string{"Nope"}, c.NotFound)
	})
	t.Run("no text is invalid", func(t *testing.T) {
		_, err := m.UpdateComment(t.Context(), &model.Comment{Ref: "Helper"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_DeleteComment(t *testing.T) {
	m := project(t)
	t.Run("removes the comments of the file", func(t *testing.T) {
		got, err := m.DeleteComment(t.Context(), "lib/lib.go", model.CommentOptions{DocOnly: true})
		require.NoError(t, err)
		assert.Equal(t, 2, got.Removed)
		assert.NotContains(t, read(t, m, "lib/lib.go"), "// Helper helps.")
	})
}
