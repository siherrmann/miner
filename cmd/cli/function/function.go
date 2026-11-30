// Package function is the function resource of the command line: update,
// delete, get and list function, move function. It also holds what a function
// and a type share, the declaration get prints (cli.Declaration) and the change
// update, delete and move print (cli.Change), which package type prints too.
package function

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the function commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		source, to               string
		stdin, impact, noContent bool
		after                    int
	)
	impactFlag := func(f *pflag.FlagSet) { cli.ImpactFlag(f, &impact) }
	return []cli.Command{
		{
			Verb: cli.Update, Kind: "function", Key: "ref",
			Short: "Replace a function with new source (--source, --stdin), its doc comment included",
			Long:  cli.UpdateLong("function"),
			Example: "  " + cli.Self + " update function Helper --source 'func Helper() int { return 2 }'\n" +
				"  " + cli.Self + " update function lib/lib.go:Helper --stdin < helper.go",
			Flags: func(f *pflag.FlagSet) {
				cli.SourceFlags(f, &source, &stdin)
				impactFlag(f)
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				text, err := c.Text(source, stdin)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				ch, err := cli.NewChange(ctx, m, cli.Update, "function", key, impact)
				if err != nil {
					return nil, err
				}
				f, err := m.UpdateFunction(ctx, &model.Function{Ref: key, Source: text})
				if err != nil {
					return nil, err
				}
				ch.Node = f.Node
				return ch, nil
			},
		},
		{
			Verb: cli.Delete, Kind: "function", Key: "ref",
			Short: "Delete a function with its doc comment",
			Long:  cli.RefLong + " Nothing that calls it is rewritten; --impact lists the callers first.",
			Flags: impactFlag,
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				ch, err := cli.NewChange(ctx, m, cli.Delete, "function", key, impact)
				if err != nil {
					return nil, err
				}
				if ch.Node, err = m.DeleteFunction(ctx, key); err != nil {
					return nil, err
				}
				return ch, nil
			},
		},
		{
			Verb: cli.Get, Kind: "function", Key: "ref",
			Short: "Show a function: its source, its doc comment and where it is",
			Long:  cli.RefLong,
			Flags: func(f *pflag.FlagSet) { cli.NoContentFlag(f, &noContent) },
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				f, err := m.GetFunction(ctx, key)
				if err != nil {
					return cli.Lookup(ctx, m, err, key, "func")
				}
				return cli.Describe(ctx, m, &cli.Declaration{Ref: f.Ref, Source: f.Source, Node: f.Node}, noContent)
			},
		},
		{
			Verb: cli.List, Kind: "function",
			Short: "List the names of the functions and methods of the index",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				names, err := m.ListFunction(ctx)
				return cli.Names(names), err
			},
		},
		{
			Verb: cli.Move, Kind: "function", Key: "ref",
			Short: "Move a function with its doc comment to after a line (--after, 0: at the top) of a file (--to)",
			Long:  cli.MoveLong("function"),
			Flags: func(f *pflag.FlagSet) {
				cli.MoveFlags(f, &to, &after)
				impactFlag(f)
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				dst, err := c.Path(to)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				ch, err := cli.NewChange(ctx, m, cli.Move, "function", key, impact)
				if err != nil {
					return nil, err
				}
				f, err := m.MoveFunction(ctx, key, dst, after)
				if err != nil {
					return nil, err
				}
				ch.Node, ch.To, ch.After = f.Node, dst, &after
				return ch, nil
			},
		},
	}
}
