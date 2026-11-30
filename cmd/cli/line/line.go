// Package line is the line resource of the command line: create, update and
// delete line, the edits of a file by line number that get file shows.
package line

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the line commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		content           string
		stdin             bool
		after, start, end int
		updateFlags       *pflag.FlagSet
	)
	textFlags := func(f *pflag.FlagSet, what string) {
		f.StringVar(&content, "content", "", what)
		f.BoolVar(&stdin, "stdin", false, "read the text from stdin")
	}
	rangeFlags := func(f *pflag.FlagSet) {
		f.IntVar(&start, "start", 0, "the first line (1-based, as get file shows it)")
		f.IntVar(&end, "end", 0, "the last line, included")
		_ = cobra.MarkFlagRequired(f, "start") // fails only for a flag not registered
		_ = cobra.MarkFlagRequired(f, "end")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "line", Key: "file", Path: true,
			Short: "Insert lines into a file after line --after (0: at the top), leaving every other line as it is",
			Long: "Line numbers are the ones get file shows. Inserting shifts the lines below, so read the file again " +
				"before the next edit by line number.",
			Example: "  " + cli.Self + " create line main.go --after 3 --content 'import \"fmt\"'\n" +
				"  " + cli.Self + " create line main.go --after 0 --stdin < header.txt",
			Flags: func(f *pflag.FlagSet) {
				f.IntVar(&after, "after", 0, "the line to insert after (0: at the top)")
				_ = cobra.MarkFlagRequired(f, "after") // fails only for a flag not registered
				textFlags(f, "the lines to insert")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				text, err := c.Text(content, stdin)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				l, err := m.CreateLine(ctx, &model.Line{Path: key, After: after, Text: text})
				return (*line)(l), err
			},
		},
		{
			Verb: cli.Update, Kind: "line", Key: "file", Path: true,
			Short: "Replace lines --start to --end (both included) of a file with --content (--stdin: read it from stdin)",
			Long: "Line numbers are the ones get file shows. An empty --content removes the lines, like delete line. " +
				"The new text may have more or fewer lines than the range, so read the file again before the next edit " +
				"by line number.",
			Example: "  " + cli.Self + " update line main.go --start 5 --end 7 --content 'func main() {}'",
			Flags: func(f *pflag.FlagSet) {
				updateFlags = f
				rangeFlags(f)
				textFlags(f, "the new text of the lines")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				if !updateFlags.Changed("content") && !stdin {
					return nil, fmt.Errorf("%w: give the new text: --content or --stdin", model.ErrInvalid)
				}
				text, err := c.Text(content, stdin)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				l, err := m.UpdateLine(ctx, &model.Line{Path: key, Start: start, End: end, Text: text})
				return (*line)(l), err
			},
		},
		{
			Verb: cli.Delete, Kind: "line", Key: "file", Path: true,
			Short: "Delete lines --start to --end (both included) of a file",
			Long: "Line numbers are the ones get file shows. Deleting shifts the lines below, so read the file again " +
				"before the next edit by line number.",
			Flags: rangeFlags,
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				return nil, m.DeleteLine(ctx, key, start, end)
			},
		},
	}
}

// line is the lines create and update line changed: an insert after After
// (Start is 0) or the range Start..End, removed when Text is empty.
type line model.Line

// String says which lines of which file changed and how.
func (l *line) String() string {
	switch {
	case l.Start == 0:
		n := strings.Count(strings.TrimSuffix(l.Text, "\n"), "\n") + 1
		return fmt.Sprintf("inserted %d line%s after line %d in %s", n, plural(n), l.After, l.Path)
	case l.Text == "":
		return fmt.Sprintf("deleted lines %d-%d of %s", l.Start, l.End, l.Path)
	}
	return fmt.Sprintf("replaced lines %d-%d of %s", l.Start, l.End, l.Path)
}

// Keys is the path of the file.
func (l *line) Keys() []string { return []string{l.Path} }

// plural is the "s" of a count other than one.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
