// Package importcmd is the import resource of the command line (cli/import;
// import is a keyword of Go): list import, the imports of one file as
// written.
package importcmd

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the import commands.
func Resource(c *cli.CLI) []cli.Command {
	var file string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "import",
			Short:   "List the imports of a file (--file): alias and path, as written",
			Long:    "A file of a language without import parsing lists none.",
			Example: "  " + cli.Self + " list import --file main.go",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&file, "file", "", "the file")
				_ = cobra.MarkFlagRequired(f, "file") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				path, err := c.Path(file)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				imports, err := m.ListImport(ctx, path)
				return list(imports), err
			},
		},
	}
}

// list is the imports list import prints.
type list []model.Import

// Columns are the columns of an import.
func (l list) Columns() []string { return []string{"alias", "path", "line"} }

// Rows is a row per import.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, imp := range l {
		rows = append(rows, []string{imp.Alias, imp.Path, strconv.Itoa(imp.Line)})
	}
	return rows
}

// Keys are the import paths as written.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, imp := range l {
		keys = append(keys, imp.Path)
	}
	return keys
}
