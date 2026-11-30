// Package variable is the variable resource of the command line: list
// variable, the variables of a name, optionally in one function.
package variable

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the variable commands.
func Resource(c *cli.CLI) []cli.Command {
	var name, scope string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "variable",
			Short: "List the variables of a name (--name), optionally only those of one function (--scope)",
			Long: "-o id prints the scopes, the functions list usage takes: " +
				cli.Self + " list usage --variable NAME --scope SCOPE.",
			Example: "  " + cli.Self + " list variable --name err --scope main",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&name, "name", "", "the variable name")
				f.StringVar(&scope, "scope", "", "only the variables declared in this function")
				_ = cobra.MarkFlagRequired(f, "name") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				vars, err := m.ListVariable(ctx, model.VariableFilter{Name: name, Scope: scope})
				return list(vars), err
			},
		},
	}
}

// list is the variables list variable prints.
type list []*model.Node

// Columns are the columns of a variable.
func (l list) Columns() []string { return []string{"name", "scope", "file", "line"} }

// Rows is a row per variable.
func (l list) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, v := range l {
		rows = append(rows, []string{v.Name, v.Scope, v.FilePath, strconv.Itoa(v.Line)})
	}
	return rows
}

// Keys are the scopes of the variables, what list usage takes with --scope.
func (l list) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, v := range l {
		keys = append(keys, v.Scope)
	}
	return keys
}
