package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_ListDiagnostic(t *testing.T) {
	m := project(t)
	t.Run("a clean write has none", func(t *testing.T) {
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "lib/lib.go", Content: "package lib\n\nfunc Helper() int { return 1 }\n"})
		require.NoError(t, err)
		got, err := m.ListDiagnostic(t.Context())
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("a broken write is reported once", func(t *testing.T) {
		_, err := m.UpdateFile(t.Context(), &model.File{Path: "lib/lib.go", Content: "package lib\n\nfunc Helper() int { x := \"oops }\n"})
		require.NoError(t, err)
		got, err := m.ListDiagnostic(t.Context())
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Equal(t, "lib/lib.go", got[0].Path)
		again, err := m.ListDiagnostic(t.Context())
		require.NoError(t, err)
		assert.Empty(t, again)
	})
}
