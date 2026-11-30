// Package replace is the replace verb of the command line: a literal
// search and replace across every indexed file, guarded against rewriting
// more than the caller meant.
package replace

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the replace command.
func Resource(c *cli.CLI) []cli.Command {
	var (
		with string
		all  bool
	)
	return []cli.Command{
		{
			Verb: cli.Replace, Key: "search",
			Short: "Replace the same literal text in every indexed file (--with)",
			Long: "Every place the literal text SEARCH appears in an indexed file is replaced with --with, and every " +
				"change is recorded in the history. A blacklisted or sealed file is left alone and reported. Without " +
				"--all a replace across more than a handful of files, or of one place inside a declaration (better " +
				"edited by name: `update function`, `update type`), is refused and changes nothing.",
			Example: "  " + cli.Self + " replace OldName --with NewName\n" +
				"  " + cli.Self + " replace 'v1.2.3' --with 'v1.2.4' --all",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&with, "with", "", "the text that replaces SEARCH (may be empty)")
				_ = cobra.MarkFlagRequired(f, "with") // fails only for a flag not registered
				f.BoolVar(&all, "all", false, "allow a replace that rewrites more than a handful of files, or only one place")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				r, err := m.Replace(ctx, &model.Replace{Search: key, With: with, All: all})
				return (*replaced)(r), err
			},
		},
	}
}

// replaced is what one replace did, as replace prints it.
type replaced model.Replace

// String says how many places were replaced and which files were left
// alone.
func (r *replaced) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Successfully replaced '%s' with '%s' across %d locations\n", r.Search, r.With, r.Count)
	if len(r.Skipped) > 0 {
		fmt.Fprintf(&b, "Skipped %d blacklisted file(s), ask the user to change these directly:\n", len(r.Skipped))
		for _, p := range r.Skipped {
			fmt.Fprintf(&b, "  - %s\n", p)
		}
	}
	return b.String()
}

// Keys is the text searched for, the key of the command.
func (r *replaced) Keys() []string { return []string{r.Search} }
