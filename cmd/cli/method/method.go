// Package method is the method resource of the command line: list method,
// the methods attached to a type.
package method

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the method commands.
func Resource(c *cli.CLI) []cli.Command {
	var typ string
	return []cli.Command{
		{
			Verb: cli.List, Kind: "method",
			Short: "List the methods attached to a type (--type)",
			Long: "Methods are matched by the bare name of their receiver, so when the type is declared in more " +
				"than one file the list says so: the methods may belong to any of them.",
			Example: "  " + cli.Self + " list method --type Miner",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&typ, "type", "", "the type whose methods to list")
				_ = cobra.MarkFlagRequired(f, "type") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.ListMethod(ctx, typ)
				return (*list)(got), err
			},
		},
	}
}

// list is what list method prints: the methods of Type and the files that
// declare Type (more than one: the methods may belong to any of them).
type list model.MethodList

// String is a line per method and a note when the type is declared in more
// than one file.
func (l *list) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d methods for %s:\n", len(l.Methods), l.Type)
	for _, m := range l.Methods {
		fmt.Fprintf(&sb, " - %s (%s:%d)\n", m.Name, m.FilePath, m.Line)
	}
	if len(l.Locations) > 1 {
		fmt.Fprintf(&sb, "Note: %s is itself defined in %d files (%s) -- methods above may belong to any of them\n",
			l.Type, len(l.Locations), strings.Join(l.Locations, ", "))
	}
	return sb.String()
}

// Keys are the path:Name of the methods.
func (l *list) Keys() []string {
	keys := make([]string, 0, len(l.Methods))
	for _, m := range l.Methods {
		keys = append(keys, m.FilePath+":"+m.Name)
	}
	return keys
}
