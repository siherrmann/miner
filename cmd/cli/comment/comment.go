// Package comment is the comment resource of the command line: update
// comment writes the doc comment of a function or type (with --batch those of
// several declarations of one file), delete comment removes the comments of a
// declaration, a file or a folder.
package comment

import (
	"context"
	"fmt"
	"strings"

	gwparser "github.com/siherrmann/graphWriter/parser"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the comment commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		text                  string
		stdin, batch, docOnly bool
	)
	return []cli.Command{
		{
			Verb: cli.Update, Kind: "comment", Key: "ref", Path: true,
			Short: "Write the doc comment of a function or type, in the comment style of its language (--text, --stdin; --batch: several of one file)",
			Long: "Writes the text as the doc comment directly above the function or type, over the one it has. " +
				"The source of the declaration is not touched, only its comment. REF is a bare name or path:Name; " +
				"write \\n in --text for a line break, or read a long text with --stdin.\n\n" +
				"With --batch REF is a file and the text has one line per declaration of it, as Name: text; a line " +
				"that does not start with a name and a colon continues the text above it. A name that is not in " +
				"the file is reported and the others are still written.",
			Example: "  " + cli.Self + " update comment lib/lib.go:Helper --text 'Helper returns one.'\n" +
				"  " + cli.Self + " update comment lib/lib.go --batch --stdin < comments.txt",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&text, "text", "", "the comment (with --batch: one Name: text line per declaration)")
				f.BoolVar(&stdin, "stdin", false, "read the text from stdin")
				f.BoolVar(&batch, "batch", false, "REF is a file, the text one Name: text line per declaration of it")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				body, err := c.Text(text, stdin)
				if err != nil {
					return nil, err
				}
				if !stdin && !batch {
					// The one-line spelling of a multi-line text, as graphWriter writes it.
					body = gwparser.UnescapeText(body)
				}
				if strings.TrimSpace(body) == "" {
					if batch {
						return nil, fmt.Errorf("%w: give one line per declaration, as Name: text: %s update comment %s --batch --text 'Name: text'", model.ErrInvalid, cli.Self, key)
					}
					return nil, fmt.Errorf("%w: say what %s is for: %s update comment %s --text 'text'", model.ErrInvalid, key, cli.Self, key)
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				out, err := m.UpdateComment(ctx, &model.Comment{Ref: key, Text: body, Batch: batch})
				return (*comment)(out), err
			},
		},
		{
			Verb: cli.Delete, Kind: "comment", Key: "scope", Path: true,
			Short: "Delete the comments of a function, type, file or folder (--doc-only: only the doc comments)",
			Long: "SCOPE is a function or type (a name, or path:Name: its doc comment and the comments inside it), a " +
				"file, or a folder (every indexed file below it). Comments are found with the comment syntax of " +
				"each language, so text that only looks like a comment, inside a string, is left alone, and so are " +
				"comments that are instructions to a tool (a build constraint, nolint, a shebang, the cgo " +
				"preamble). --doc-only deletes only the doc comments above declarations and keeps the comments " +
				"inside function bodies. Undo with: " + cli.Self + " revert change SEQ.",
			Flags: func(f *pflag.FlagSet) {
				f.BoolVar(&docOnly, "doc-only", false, "delete only the doc comments above declarations")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				res, err := m.DeleteComment(ctx, key, model.CommentOptions{DocOnly: docOnly})
				return (*deleted)(res), err
			},
		},
	}
}

// comment is a written doc comment, or with Batch the batch of them, as
// update comment prints it.
type comment model.Comment

// String says what was written where, and for a batch what was not found.
func (c *comment) String() string {
	if !c.Batch {
		if c.Node == nil {
			return "Wrote the comment of " + c.Ref + "\n"
		}
		return fmt.Sprintf("Wrote the comment of %s in %s\n", c.Node.Name, c.Node.FilePath)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Wrote %d comment(s) in %s: %s\n", len(c.Done), c.Ref, strings.Join(c.Done, ", "))
	if len(c.NotFound) > 0 {
		fmt.Fprintf(&sb, "Not found in that file, so not written: %s\n", strings.Join(c.NotFound, ", "))
	}
	return sb.String()
}

// Keys are the declarations whose comment was written, as path:Name.
func (c *comment) Keys() []string {
	if !c.Batch {
		if c.Node == nil {
			return []string{c.Ref}
		}
		return []string{c.Node.FilePath + ":" + c.Node.Name}
	}
	keys := make([]string, 0, len(c.Done))
	for _, name := range c.Done {
		keys = append(keys, c.Ref+":"+name)
	}
	return keys
}

// deleted is what delete comment did.
type deleted model.CommentsDeleted

// String says how many comments went in how many files, and what was left
// alone and why.
func (d *deleted) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Deleted %d comment(s) in %d file(s) of %s\n", d.Removed, len(d.Files), d.Scope)
	if d.Kept > 0 {
		fmt.Fprintf(&sb, "Kept %d comment(s) that are instructions to a tool (build constraints, nolint, ...)\n", d.Kept)
	}
	if len(d.Skipped) > 0 {
		fmt.Fprintf(&sb, "Skipped %d protected file(s), ask the user to change these directly: %s\n", len(d.Skipped), strings.Join(d.Skipped, ", "))
	}
	if len(d.Unreadable) > 0 {
		fmt.Fprintf(&sb, "Left alone, their comments cannot be told from the text around them: %s\n", strings.Join(d.Unreadable, ", "))
	}
	return sb.String()
}

// Keys are the files whose comments were deleted.
func (d *deleted) Keys() []string { return d.Files }
