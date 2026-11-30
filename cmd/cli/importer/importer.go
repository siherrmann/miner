// Package importer is the importer resource of the command line: list
// importer, every file that imports a package.
package importer

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the importer commands.
func Resource(c *cli.CLI) []cli.Command {
	var pkg string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "importer",
			Short: "List every file that imports a package (--package: its path, or the last elements of it)",
			Example: "  " + cli.Self + " list importer --package github.com/siherrmann/miner/db\n" +
				"  " + cli.Self + " list importer --package cobra",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&pkg, "package", "", "the package: its import path, or the last elements of it")
				_ = cobra.MarkFlagRequired(f, "package") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.ListImporter(ctx, pkg)
				return list(got), err
			},
		},
	}
}

// list is the imports list importer prints, by file and line.
type list []model.Importer

// Columns are the columns of an importer.
func (l list) Columns() []string { return []string{"file", "line", "path"} }

// Rows is a row per import.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, imp := range l {
		rows = append(rows, []string{imp.FilePath, strconv.Itoa(imp.Line), imp.Path})
	}
	return rows
}

// Keys are the importing files.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, imp := range l {
		keys = append(keys, imp.FilePath)
	}
	return keys
}
