// Package atom is the atom resource of the command line: list atom, the
// units of text the knowledge workspace holds, each known by its content
// hash.
package atom

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the atom commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		filter model.AtomFilter
		dir    string
	)
	return []cli.Command{
		{
			Verb: cli.List, Kind: "atom",
			Short: "List the atoms of the knowledge workspace, each with its hash, its place and its text",
			Long: "The atoms are the units of text index cuts the documents into; every content hash is listed once, " +
				"in path order. --after and --limit page the list: --after is the hash of the last atom of the page before.",
			Example: "  " + cli.Self + " list atom --prefix docs\n  " + cli.Self + " list atom --head-only -o json",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&filter.Prefix, "prefix", "", "only the documents under this folder or path")
				f.BoolVar(&filter.HeadOnly, "head-only", false, "only the documents under folders with the memory head on")
				cli.FolderFlag(f, &dir)
				f.StringVar(&filter.After, "after", "", "only the atoms after the one with this hash")
				f.IntVar(&filter.Limit, "limit", 0, "the most atoms listed (default all)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				var err error
				if filter.Dir, err = c.Folder(dir); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				refs, err := m.ListAtom(ctx, filter)
				if err != nil {
					return nil, err
				}
				l := cli.AtomList{Atoms: make([]cli.Atom, 0, len(refs))}
				for _, a := range refs {
					l.Atoms = append(l.Atoms, cli.Atom{Hash: a.Hash, Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Read: a.Text})
				}
				l.Title = fmt.Sprintf("%d atoms", len(l.Atoms))
				return l, nil
			},
		},
	}
}
