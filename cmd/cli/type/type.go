// Package typecmd is the type resource of the command line (cli/type; type is
// a keyword of Go): update, delete, get and list type, move type. A type is
// printed like a function, with what package function holds for both.
package typecmd

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the type commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		source, to               string
		stdin, impact, noContent bool
		after                    int
	)
	impactFlag := func(f *pflag.FlagSet) { cli.ImpactFlag(f, &impact) }
	return []cli.Command{
		{
			Verb: cli.Update, Kind: "type", Key: "ref",
			Short: "Replace a type with new source (--source, --stdin), its doc comment included",
			Long:  cli.UpdateLong("type"),
			Example: "  " + cli.Self + " update type Config --source 'type Config struct{ Name string }'\n" +
				"  " + cli.Self + " update type lib/lib.go:Config --stdin < config.go",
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
				ch, err := cli.NewChange(ctx, m, cli.Update, "type", key, impact)
				if err != nil {
					return nil, err
				}
				t, err := m.UpdateType(ctx, &model.Type{Ref: key, Source: text})
				if err != nil {
					return nil, err
				}
				ch.Node = t.Node
				return ch, nil
			},
		},
		{
			Verb: cli.Delete, Kind: "type", Key: "ref",
			Short: "Delete a type with its doc comment",
			Long:  cli.RefLong + " Nothing that uses it is rewritten; --impact lists the callers first.",
			Flags: impactFlag,
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				ch, err := cli.NewChange(ctx, m, cli.Delete, "type", key, impact)
				if err != nil {
					return nil, err
				}
				if ch.Node, err = m.DeleteType(ctx, key); err != nil {
					return nil, err
				}
				return ch, nil
			},
		},
		{
			Verb: cli.Get, Kind: "type", Key: "ref",
			Short: "Show a type: its source, its doc comment, its fields and where it is",
			Long:  cli.RefLong,
			Flags: func(f *pflag.FlagSet) { cli.NoContentFlag(f, &noContent) },
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				t, err := m.GetType(ctx, key)
				if err != nil {
					return cli.Lookup(ctx, m, err, key, "type")
				}
				return cli.Describe(ctx, m, &cli.Declaration{Ref: t.Ref, Source: t.Source, Node: t.Node}, noContent)
			},
		},
		{
			Verb: cli.List, Kind: "type",
			Short: "List the names of the types of the index",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				names, err := m.ListType(ctx)
				return cli.Names(names), err
			},
		},
		{
			Verb: cli.Move, Kind: "type", Key: "ref",
			Short: "Move a type with its doc comment to after a line (--after, 0: at the top) of a file (--to)",
			Long:  cli.MoveLong("type"),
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
				ch, err := cli.NewChange(ctx, m, cli.Move, "type", key, impact)
				if err != nil {
					return nil, err
				}
				t, err := m.MoveType(ctx, key, dst, after)
				if err != nil {
					return nil, err
				}
				ch.Node, ch.To, ch.After = t.Node, dst, &after
				return ch, nil
			},
		},
	}
}
