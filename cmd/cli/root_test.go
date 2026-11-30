package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakes are commands of the tests: create note KEY with a --loud flag,
// delete note PATH without a result, get note [KEY] and the workflow step
// index [FOLDER], each returning what it was given.
func fakes() []Command {
	var loud bool
	echo := func(ctx context.Context, c *CLI, key string) (any, error) {
		if loud {
			return text(strings.ToUpper(key)), nil
		}
		return text(key), nil
	}
	return []Command{
		{Verb: Create, Kind: "note", Key: "name", Short: "Create a note", Run: echo,
			Flags: func(f *pflag.FlagSet) { f.BoolVar(&loud, "loud", false, "") }},
		{Verb: Delete, Kind: "note", Key: "path", Path: true, Run: func(context.Context, *CLI, string) (any, error) { return nil, nil }},
		{Verb: Get, Kind: "note", Key: "name", KeyOptional: true, Run: echo},
		{Verb: Index, Key: "folder", KeyOptional: true, Short: "Index", Run: echo},
		{Verb: Revert, Kind: "note", Key: "name", Run: func(context.Context, *CLI, string) (any, error) { return nil, errTest }},
	}
}

// execute runs args with the fakes and returns what was printed.
func execute(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	c, out, errOut := testCLI(t)
	err = Execute(t.Context(), c, fakes(), args)
	return out.String(), errOut.String(), err
}

func TestNewRoot(t *testing.T) {
	t.Run("the help lists the verbs that have commands, grouped and in order", func(t *testing.T) {
		out, _, err := execute(t, "--help")
		require.NoError(t, err)
		crud := strings.Index(out, "Resources (VERB KIND [KEY]):")
		verbs := strings.Index(out, "Verbs of a resource (VERB KIND KEY):")
		direct := strings.Index(out, "Workflow steps (VERB [ARG]):")
		require.True(t, crud >= 0 && verbs > crud && direct > verbs, out)
		create, del, get := strings.Index(out, "\n  create "), strings.Index(out, "\n  delete "), strings.Index(out, "\n  get ")
		assert.True(t, crud < create && create < del && del < get && get < verbs, "create, delete, get in the order of Verbs")
		assert.NotContains(t, out, "\n  update ", "a verb without commands is not shown")
		assert.NotContains(t, out, "\n  completion ")
	})
	t.Run("a group without commands is not shown", func(t *testing.T) {
		c, _, _ := testCLI(t)
		root, err := NewRoot(c, fakes()[:1])
		require.NoError(t, err)
		assert.False(t, root.ContainsGroup("direct"))
		assert.True(t, root.ContainsGroup("crud"))
	})
	t.Run("a kind is a subcommand of its verb, a workflow step is the verb itself", func(t *testing.T) {
		c, _, _ := testCLI(t)
		root, err := NewRoot(c, fakes())
		require.NoError(t, err)
		cmd, _, err := root.Find([]string{"create", "note"})
		require.NoError(t, err)
		assert.Equal(t, "note NAME", cmd.Use)
		cmd, _, err = root.Find([]string{"index"})
		require.NoError(t, err)
		assert.Equal(t, "index [FOLDER]", cmd.Use)
		assert.Equal(t, "direct", cmd.GroupID)
	})
	for name, cmds := range map[string][]Command{
		"a word that is no verb":    {{Verb: "query", Kind: "x"}},
		"a workflow step with kind": {{Verb: Index, Kind: "x"}},
		"a resource verb no kind":   {{Verb: Get}},
		"a command twice":           {{Verb: Get, Kind: "x"}, {Verb: Get, Kind: "x"}},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			c, _, _ := testCLI(t)
			_, err := NewRoot(c, cmds)
			assert.Error(t, err)
		})
	}
}

func TestCobraCommand(t *testing.T) {
	t.Run("the key is the one argument", func(t *testing.T) {
		out, _, err := execute(t, "create", "note", "hello")
		require.NoError(t, err)
		assert.Equal(t, "hello\n", out)
	})
	t.Run("a second argument is refused", func(t *testing.T) {
		_, _, err := execute(t, "create", "note", "a", "b")
		assert.Error(t, err)
	})
	t.Run("a missing key is refused unless optional", func(t *testing.T) {
		_, _, err := execute(t, "create", "note")
		assert.Error(t, err)
		_, _, err = execute(t, "get", "note")
		assert.NoError(t, err)
	})
	t.Run("the flags of the command reach Run", func(t *testing.T) {
		out, _, err := execute(t, "create", "note", "hello", "--loud")
		require.NoError(t, err)
		assert.Equal(t, "HELLO\n", out)
	})
	t.Run("a path key is a store path and a result of nil prints what was done", func(t *testing.T) {
		c, out, _ := testCLI(t)
		require.NoError(t, Execute(t.Context(), c, fakes(), []string{"delete", "note", filepath.Join(c.Dir, "sub", "n.md")}))
		assert.Equal(t, "deleted note sub/n.md\n", out.String())
	})
	t.Run("the output flag picks the format", func(t *testing.T) {
		out, _, err := execute(t, "delete", "note", "n.md", "-o", "json")
		require.NoError(t, err)
		assert.JSONEq(t, `{"verb": "delete", "kind": "note", "key": "n.md"}`, out)
		out, _, err = execute(t, "delete", "note", "n.md", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, "n.md\n", out)
	})
}

func TestExecute(t *testing.T) {
	t.Run("a failing command prints its error once to stderr and returns it", func(t *testing.T) {
		out, stderr, err := execute(t, "revert", "note", "x")
		assert.ErrorIs(t, err, errTest)
		assert.Empty(t, out)
		assert.Equal(t, "Error: "+errTest.Error()+"\n", stderr)
	})
	t.Run("an unknown command fails without the usage", func(t *testing.T) {
		_, stderr, err := execute(t, "frobnicate")
		assert.Error(t, err)
		assert.Contains(t, stderr, "unknown command")
		assert.NotContains(t, stderr, "Usage:")
	})
	t.Run("an unknown output format fails", func(t *testing.T) {
		_, _, err := execute(t, "get", "note", "-o", "yaml")
		assert.ErrorIs(t, err, ErrOutput)
	})
	t.Run("commands that do not build a tree fail", func(t *testing.T) {
		c, _, errOut := testCLI(t)
		err := Execute(t.Context(), c, []Command{{Verb: Get}}, nil)
		assert.Error(t, err)
		assert.Contains(t, errOut.String(), "Error:")
	})
	t.Run("the miner a run opened is closed", func(t *testing.T) {
		c, _, _ := testCLI(t)
		open := Command{Verb: Get, Kind: "miner", Run: func(ctx context.Context, c *CLI, _ string) (any, error) {
			_, err := c.Miner(ctx)
			return text("open"), err
		}}
		require.NoError(t, Execute(t.Context(), c, []Command{open}, []string{"get", "miner"}))
		assert.Nil(t, c.miner)
	})
	t.Run("command sorting is off", func(t *testing.T) {
		_, _, err := execute(t, "--help")
		require.NoError(t, err)
		assert.False(t, cobra.EnableCommandSorting)
	})
}
