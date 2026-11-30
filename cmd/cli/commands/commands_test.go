package commands

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
)

func TestAll(t *testing.T) {
	t.Run("the commands of every resource build one tree", func(t *testing.T) {
		c := cli.New(nil, nil, nil)
		all := All(c)
		require.NotEmpty(t, all)
		root, err := cli.NewRoot(c, all)
		require.NoError(t, err)
		cmd, _, err := root.Find([]string{"get", "file"})
		require.NoError(t, err)
		assert.Equal(t, "file PATH", cmd.Use)
	})
}
