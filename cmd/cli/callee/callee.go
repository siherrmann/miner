// Package callee is the callee resource of the command line: list callee,
// everything a function calls.
package callee

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the callee commands.
func Resource(c *cli.CLI) []cli.Command {
	var of string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "callee",
			Short: "List everything a function or method (--of) calls, with where each one is",
			Long: "--of is a bare name or path:Name. A callee without a file is not declared in the project " +
				"(the standard library, a dependency).",
			Example: "  " + cli.Self + " list callee --of LoadDB",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&of, "of", "", "the function: a bare name or path:Name")
				_ = cobra.MarkFlagRequired(f, "of") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.ListCallee(ctx, of)
				if err != nil {
					return nil, err
				}
				return list(got.Callees), nil
			},
		},
	}
}

// list is the callees list callee prints, in name order.
type list []model.Callee

// Columns are the columns of a callee.
func (l list) Columns() []string { return []string{"name", "qualifier", "file", "line"} }

// Rows is a row per callee; one outside the project has no file and line.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, ce := range l {
		line := ""
		if ce.FilePath != "" {
			line = strconv.Itoa(ce.Line)
		}
		rows = append(rows, []string{ce.Name, ce.Qualifier, ce.FilePath, line})
	}
	return rows
}

// Keys are the names of the callees.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, ce := range l {
		keys = append(keys, ce.Name)
	}
	return keys
}
