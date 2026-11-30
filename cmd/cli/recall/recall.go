// Package recall is the recall resource of the command line: update and get
// recall, the configuration of the curve selection (the signature of the
// token rows and the scope the index keeps a cloud of) and the state of its
// cloud.
package recall

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the recall commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		sig   string
		scope model.RowFilter
	)
	return []cli.Command{
		{
			Verb: cli.Update, Kind: "recall",
			Short: "Configure the curve selection: the signature of the token rows and the scope the index keeps a cloud of",
			Long: "The signature names the model and everything that changes its rows (model file, layer, how the text is cut " +
				"and tokenised); rows of another signature are never mixed in. The scope says which atoms the cloud holds. " +
				"Once every atom of the scope has its rows (list row --pending, create row) and the background rows are " +
				"handed in (create background), index builds the cloud and search --rows searches it. A new signature or " +
				"scope replaces the old; the change is journaled.",
			Example: "  " + cli.Self + " update recall --sig 'gemma-4-e4b|layer=14'\n" +
				"  " + cli.Self + " update recall --sig 'gemma-4-e4b|layer=14' --no-tests --skip-ext .css,.svg --skip-prefix vendor",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&sig, "sig", "", "the signature of the token rows")
				_ = cobra.MarkFlagRequired(f, "sig") // fails only for a flag not registered
				f.StringVar(&scope.Prefix, "prefix", "", "only the documents under this folder or path")
				cli.FolderFlag(f, &scope.Dir)
				f.BoolVar(&scope.NoTests, "no-tests", false, "leave out the test files")
				f.StringSliceVar(&scope.SkipExt, "skip-ext", nil, "leave out the files with these extensions, with the dot (repeatable, or comma-separated)")
				f.StringSliceVar(&scope.SkipPrefix, "skip-prefix", nil, "leave out the documents under these folders (repeatable, or comma-separated)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				var err error
				if scope.Dir, err = c.Folder(scope.Dir); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				r, err := m.UpdateRecall(ctx, &model.Recall{Sig: sig, Scope: scope})
				return (*recall)(r), err
			},
		},
		{
			Verb: cli.Get, Kind: "recall",
			Short: "Report the curve selection: its signature and scope, which rows are missing, whether its cloud is built and current",
			Long: "The signature and scope configured with update recall, the atoms of the scope with and without rows " +
				"(list row --pending lists those without, create row hands them in), whether the rows of the background " +
				"question are missing (create background), and whether the cloud is built from what is handed in now: " +
				"index builds it once nothing is missing, and search --rows searches it.",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				r, err := m.GetRecall(ctx)
				if errors.Is(err, model.ErrNotFound) {
					return nil, fmt.Errorf("%w; configure it with: %s update recall --sig <signature>", err, cli.Self)
				}
				return (*recall)(r), err
			},
		},
	}
}

// recall is the curve selection as update and get recall print it.
type recall model.Recall

// String is what is configured, what is missing and what to run next.
func (r *recall) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "signature: %s\nscope: %s\n", r.Sig, scopeText(r.Scope))
	fmt.Fprintf(&b, "atoms: %d, %d with rows", r.Atoms, r.Atoms-r.MissingRows)
	if r.MissingRows > 0 {
		fmt.Fprintf(&b, ", %d without ('%s list row --pending', then '%s create row')", r.MissingRows, cli.Self, cli.Self)
	}
	b.WriteString("\n")
	if r.MissingBackground {
		fmt.Fprintf(&b, "background: missing -- the model reads the background question %q ('%s create background')\n", r.Background, cli.Self)
	} else {
		b.WriteString("background: handed in\n")
	}
	switch {
	case r.Current:
		fmt.Fprintf(&b, "cloud: current ('%s search --rows question.json')\n", cli.Self)
	case r.Atoms == 0:
		fmt.Fprintf(&b, "cloud: the scope holds no atoms ('%s index' reads the project)\n", cli.Self)
	case r.MissingRows > 0 || r.MissingBackground:
		b.WriteString("cloud: waits for the rows above\n")
	case r.Built:
		fmt.Fprintf(&b, "cloud: built from older rows ('%s index' builds it again)\n", cli.Self)
	default:
		fmt.Fprintf(&b, "cloud: not built yet ('%s index' builds it)\n", cli.Self)
	}
	return b.String()
}

// Keys is the signature.
func (r *recall) Keys() []string { return []string{r.Sig} }

// scopeText is the scope s in words.
func scopeText(s model.RowFilter) string {
	var parts []string
	if s.Dir != "" {
		parts = append(parts, "indexed folder "+s.Dir)
	}
	if s.Prefix != "" {
		parts = append(parts, "under "+s.Prefix)
	}
	if s.NoTests {
		parts = append(parts, "no tests")
	}
	if len(s.SkipExt) > 0 {
		parts = append(parts, "without "+strings.Join(s.SkipExt, ", "))
	}
	if len(s.SkipPrefix) > 0 {
		parts = append(parts, "not under "+strings.Join(s.SkipPrefix, ", "))
	}
	if len(parts) == 0 {
		return "every atom of the project"
	}
	return strings.Join(parts, "; ")
}
