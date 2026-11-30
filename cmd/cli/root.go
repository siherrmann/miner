package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// NewRoot builds the command tree of one run from cmds: one cobra command per
// verb that has commands, in the order of Verbs and grouped by Groups, under
// it one per kind in the order of cmds; a direct verb is its command itself.
// Two commands for the same verb and kind, a direct verb with a kind or a
// resource verb without one are refused.
func NewRoot(c *CLI, cmds []Command) (*cobra.Command, error) {
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:   "miner-cli",
		Short: "Index a project, then query, change and search it, with every change recorded",
		Long: "The miner parses a project into a symbol index and a knowledge workspace and changes the code " +
			"through it. Every command is VERB KIND [KEY] (get function Run, create file a.go, revert change 3); " +
			"only the workflow steps index, search and replace take no kind. " +
			"Every change is written to the files, the index and the history in the same run; revert takes it back.",
		PersistentPreRunE: func(*cobra.Command, []string) error { return c.check() },
		SilenceErrors:     true,
		SilenceUsage:      true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetIn(c.In)
	root.SetOut(c.Out)
	root.SetErr(c.Err)
	c.addFlags(root.PersistentFlags())
	// A group shows only with a verb in it: the help lists no empty heading.
	for _, g := range Groups {
		if slices.ContainsFunc(cmds, func(cmd Command) bool { return slices.Contains(g.Verbs, cmd.Verb) }) {
			root.AddGroup(&cobra.Group{ID: g.ID, Title: g.Title})
		}
	}

	seen := map[string]bool{}
	for _, cmd := range cmds {
		id := string(cmd.Verb) + " " + cmd.Kind
		switch {
		case cmd.Verb.Group() == "":
			return nil, fmt.Errorf("command %q: %q is no verb", id, cmd.Verb)
		case cmd.Verb.Direct() != (cmd.Kind == ""):
			return nil, fmt.Errorf("command %q: a workflow step has no kind, a resource verb has one", id)
		case seen[id]:
			return nil, fmt.Errorf("command %q is defined twice", id)
		}
		seen[id] = true
	}
	for _, v := range Verbs {
		var parent *cobra.Command
		for _, cmd := range cmds {
			if cmd.Verb != v {
				continue
			}
			if v.Direct() {
				cc := cobraCommand(c, cmd, string(v))
				cc.GroupID = v.Group()
				root.AddCommand(cc)
				continue
			}
			if parent == nil {
				parent = &cobra.Command{Use: string(v), Short: v.Short(), GroupID: v.Group()}
				root.AddCommand(parent)
			}
			parent.AddCommand(cobraCommand(c, cmd, cmd.Kind))
		}
	}
	return root, nil
}

// cobraCommand is the cobra command of cmd, named name: the key is its one
// positional argument, the result is printed with Print and the diagnostics of
// what it wrote after it.
func cobraCommand(c *CLI, cmd Command, name string) *cobra.Command {
	use, args := name, cobra.NoArgs
	switch key := strings.ToUpper(cmd.Key); {
	case key != "" && cmd.KeyOptional:
		use, args = name+" ["+key+"]", cobra.MaximumNArgs(1)
	case key != "":
		use, args = name+" "+key, cobra.ExactArgs(1)
	}
	cc := &cobra.Command{
		Use:     use,
		Short:   cmd.Short,
		Long:    cmd.Long,
		Example: cmd.Example,
		Args:    args,
		RunE: func(cc *cobra.Command, args []string) error {
			ctx := cc.Context()
			key := ""
			if len(args) == 1 {
				key = args[0]
			}
			if cmd.Path && key != "" {
				p, err := c.Path(key)
				if err != nil {
					return err
				}
				key = p
			}
			v, err := cmd.Run(ctx, c, key)
			if err != nil {
				return err
			}
			if v == nil {
				v = Done{Verb: cmd.Verb, Kind: cmd.Kind, Key: key}
			}
			if err := Print(c, v); err != nil {
				return err
			}
			return c.printDiagnostics(ctx)
		},
	}
	if cmd.Flags != nil {
		cmd.Flags(cc.Flags())
	}
	return cc
}

// Execute runs the command line args with the commands cmds and closes what
// the run opened. A failing run's error is printed once, to c.Err, and
// returned: the caller exits with 1.
func Execute(ctx context.Context, c *CLI, cmds []Command, args []string) error {
	root, err := NewRoot(c, cmds)
	if err == nil {
		root.SetArgs(args)
		err = root.ExecuteContext(ctx)
		// Closing releases a memory mapping and does no I/O a cancelled
		// context could still stop: the command is done.
		err = errors.Join(err, c.Close(context.WithoutCancel(ctx)))
	}
	if err != nil {
		fmt.Fprintln(c.Err, "Error:", err)
	}
	return err
}
