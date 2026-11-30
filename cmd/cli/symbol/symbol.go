// Package symbol is the symbol resource of the command line: list symbol, the
// top-level declarations of one file, its structural overview.
package symbol

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the symbol commands.
func Resource(c *cli.CLI) []cli.Command {
	var file string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "symbol",
			Short: "List the top-level declarations of a file (--file) in source order, its structural overview",
			Long: "A method is listed as Type.method, the spelling get function takes. A file that is not indexed, or " +
				"of a language without symbols, lists none.",
			Example: "  " + cli.Self + " list symbol --file main.go",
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
				got, err := m.ListSymbol(ctx, path)
				return list(got), err
			},
		},
	}
}

// qualified is the name of s as a ref: Scope.Name for a method.
func qualified(s model.Symbol) string {
	if s.Scope != "" {
		return s.Scope + "." + s.Name
	}
	return s.Name
}

// list is the symbols list symbol prints, in source order.
type list []model.Symbol

// Columns are the columns of a symbol.
func (l list) Columns() []string { return []string{"type", "name", "line", "end", "doc"} }

// Rows is a row per symbol.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, s := range l {
		rows = append(rows, []string{s.Type, qualified(s), strconv.Itoa(s.Line), strconv.Itoa(s.EndLine), s.DocComment})
	}
	return rows
}

// Keys are the names of the symbols, Type.method for a method.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, s := range l {
		keys = append(keys, qualified(s))
	}
	return keys
}
