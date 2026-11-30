package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/knowledge"
)

func TestDB_setFolderAttr(t *testing.T) {
	t.Run("without the workspace nothing is set", func(t *testing.T) {
		err := (&DB{}).setFolderAttr("src", func(*knowledge.Workspace) error { return nil })
		assert.ErrorContains(t, err, "needs the knowledge workspace")
	})
	t.Run("a blacklisted folder is refused", func(t *testing.T) {
		database, _ := sealedProject(t)
		bl, err := compileBlacklist([]string{"^secret"})
		require.NoError(t, err)
		database.Blacklist = bl
		called := false
		err = database.setFolderAttr("secret", func(*knowledge.Workspace) error { called = true; return nil })
		assert.ErrorContains(t, err, "blacklisted")
		assert.False(t, called)
	})
	t.Run("the change runs on the workspace and its error is returned", func(t *testing.T) {
		database, _ := sealedProject(t)
		err := database.setFolderAttr("src", func(ws *knowledge.Workspace) error {
			assert.Same(t, database.History.Workspace(), ws)
			return assert.AnError
		})
		assert.ErrorIs(t, err, assert.AnError)
	})
}
