package retr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIndex_Heading(t *testing.T) {
	_, x := newIndex(t)
	t.Run("the nearest heading above the chunk", func(t *testing.T) {
		h, err := x.Heading(ctx, len(x.D.Chunks)-1)
		require.NoError(t, err)
		assert.Equal(t, "§ 3 Kuendigung", h)
	})
	t.Run("source code has none", func(t *testing.T) {
		h, err := x.Heading(ctx, 0)
		require.NoError(t, err)
		assert.Empty(t, h)
	})
}
