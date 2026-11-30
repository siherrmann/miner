// Package name is the name resource of the command line: list name, every
// distinct name the index holds, for programs that build a value set out of
// the graph (the symbols a constrained decoder may emit, the subjects of
// generated requests).
package name

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the name commands.
func Resource(c *cli.CLI) []cli.Command {
	var filter model.NameFilter
	return []cli.Command{
		{
			Verb: cli.List, Kind: "name",
			Short: "List every distinct name in the index, for programs (narrow with --kind, --like)",
			Long: "Lists the distinct names the graph holds -- meant for programs building a value set from the " +
				"index rather than for reading; -o id prints them one per line. Narrow with --kind " +
				"(func, type, variable, import, indexed, file, dir). --like lists the declared names close to a " +
				"name instead, closest first: the same ignoring case, one containing the other, or a few typos away.",
			Example: "  " + cli.Self + " list name --kind type -o id\n  " + cli.Self + " list name --like Helpr --limit 5",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&filter.Kind, "kind", "", "only names of this kind (func, type, variable, import, indexed, file, dir)")
				f.StringVar(&filter.Like, "like", "", "only the declared names close to this one, closest first")
				f.IntVar(&filter.Limit, "limit", 0, "the most names listed (default all)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				names, err := m.ListName(ctx, filter)
				return cli.Names(names), err
			},
		},
	}
}
