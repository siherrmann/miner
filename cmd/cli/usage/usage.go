// Package usage is the usage resource of the command line: list usage, the
// lines of one function that use a variable.
package usage

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
)

// Resource is the usage commands.
func Resource(c *cli.CLI) []cli.Command {
	var variable, scope string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "usage",
			Short:   "List the lines of a function (--scope) that use a variable (--variable)",
			Example: "  " + cli.Self + " list usage --variable err --scope main",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&variable, "variable", "", "the variable name")
				f.StringVar(&scope, "scope", "", "the function")
				_ = cobra.MarkFlagRequired(f, "variable") // fails only for a flag not registered
				_ = cobra.MarkFlagRequired(f, "scope")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				lines, err := m.ListUsage(ctx, variable, scope)
				return list(lines), err
			},
		},
	}
}

// list is the lines list usage prints.
type list []int

// Columns is the one column of a usage.
func (l list) Columns() []string { return []string{"line"} }

// Rows is a row per line.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, n := range l {
		rows = append(rows, []string{strconv.Itoa(n)})
	}
	return rows
}

// Keys are the line numbers.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, n := range l {
		keys = append(keys, strconv.Itoa(n))
	}
	return keys
}
