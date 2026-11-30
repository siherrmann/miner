// Package caller is the caller resource of the command line: list caller,
// everything that calls a function, which is also the blast radius of a
// change.
package caller

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
)

// Resource is the caller commands.
func Resource(c *cli.CLI) []cli.Command {
	var of string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "caller",
			Short: "List everything that calls a function or method (--of), with where each caller is: its blast radius",
			Long: "Lists every function that calls the target, with where each one is. --of is a bare name, or " +
				"path:Name to pick one of several functions of the same name. This is also the blast-radius " +
				"check before or after a change.",
			Example: "  " + cli.Self + " list caller --of LoadDB\n" +
				"  " + cli.Self + " list caller --of db/db.go:New",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&of, "of", "", "the function: a bare name or path:Name")
				_ = cobra.MarkFlagRequired(f, "of") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				l, err := m.ListCaller(ctx, of)
				return (*cli.Callers)(l), err
			},
		},
	}
}
