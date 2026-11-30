// Package descriptor is the descriptor resource of the command line: what a
// folder, file, function or type is for, and whether that can still be
// trusted. create, update, delete, get and list descriptor; create descriptor
// --from records a planned architecture from a graphWriter document.
package descriptor

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/siherrmann/graphWriter"
	gwparser "github.com/siherrmann/graphWriter/parser"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// fromStdin is the --from value that reads the document from stdin.
const fromStdin = "-"

// Resource is the descriptor commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		text, kind, from, folder string
		stdin, confirm, stale    bool
		kinds, statuses          []string
	)
	textFlags := func(f *pflag.FlagSet) {
		f.StringVar(&text, "text", "", `what it is for; \n is a line break`)
		f.BoolVar(&stdin, "stdin", false, "read the text from stdin")
		f.StringVar(&kind, "kind", "", "what a not yet existing path is: dir, file, func or type")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "descriptor", Key: "ref", KeyOptional: true, Path: true,
			Short: "Say what a function, type, file or folder is for (--text, --stdin), or record a planned architecture (--from)",
			Long: "A function or type that exists in the code gets a doc comment written above it, in its language's " +
				"own comment style -- named by its bare name or path:Name when the name is defined in more than " +
				"one file. A file or folder is recorded in the descriptor store. Something that does not exist yet " +
				"is recorded as planned, so a design can name what will be built before it is; --kind says what a " +
				"not yet existing path is when its name does not make that clear. A REF that already has a " +
				"descriptor is refused: change it with update descriptor.\n\n" +
				"--from reads a graphWriter document instead (a file of the project, - for stdin) and takes no REF. " +
				"Every N line is a folder, file or symbol -- its id is the path (core/agent, core/agent/run.go, " +
				"core/agent/run.go:Run), its kind attribute says dir, file, func or type -- and its D line is what " +
				"it is for. Each is created, or updated when it has a descriptor already; a node without a " +
				"description, or one that is refused, is skipped and reported.",
			Example: "  " + cli.Self + " create descriptor core/agent --text 'Runs one agent turn.'\n" +
				"  " + cli.Self + " create descriptor --from .coder/architecture.gw\n" +
				"  " + cli.Self + " create descriptor --from - < architecture.gw",
			Flags: func(f *pflag.FlagSet) {
				textFlags(f)
				f.StringVar(&from, "from", "", "a graphWriter document to record (a file of the project, - for stdin)")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				if from != "" {
					if key != "" || text != "" || stdin || kind != "" {
						return nil, fmt.Errorf("%w: --from records the nodes of the document: give no REF, --text, --stdin or --kind", model.ErrInvalid)
					}
					return createFrom(ctx, c, from)
				}
				if key == "" {
					return nil, fmt.Errorf("%w: give the REF to describe, or --from a graphWriter document", model.ErrInvalid)
				}
				body, err := textOf(c, key, text, stdin)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				d, err := m.CreateDescriptor(ctx, &model.Descriptor{Path: key, Kind: kind, Text: body})
				return (*descriptor)(d), err
			},
		},
		{
			Verb: cli.Update, Kind: "descriptor", Key: "ref", Path: true,
			Short: "Reword what a function, type, file or folder is for (--text, --stdin), or keep it after a change (--confirm)",
			Long: "Records the text as create descriptor does, over what REF had. --confirm, with no text, says a " +
				"file's or folder's descriptor is still right after the file or folder changed, so it is no " +
				"longer stale.",
			Flags: func(f *pflag.FlagSet) {
				textFlags(f)
				f.BoolVar(&confirm, "confirm", false, "the descriptor is still right: keep it as it is")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				d := &model.Descriptor{Path: key, Kind: kind, Confirm: confirm}
				if confirm {
					if text != "" || stdin {
						return nil, fmt.Errorf("%w: --confirm keeps the descriptor of %s as it is: give no text", model.ErrInvalid, key)
					}
				} else {
					var err error
					if d.Text, err = textOf(c, key, text, stdin); err != nil {
						return nil, err
					}
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				out, err := m.UpdateDescriptor(ctx, d)
				return (*descriptor)(out), err
			},
		},
		{
			Verb: cli.Delete, Kind: "descriptor", Key: "ref", Path: true,
			Short: "Forget a stored descriptor, of a folder or file everything stored below it too (a doc comment stays: delete comment removes it)",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				n, err := m.DeleteDescriptor(ctx, key)
				return &deleted{Ref: key, Count: n}, err
			},
		},
		{
			Verb: cli.Get, Kind: "descriptor", Key: "ref", Path: true,
			Short: "Show what a function, type, file or folder is for, and whether that can still be trusted",
			Long: "A function or type is named by its bare name, or path:Name when the name is defined in more than " +
				"one file; a file or folder by its path. The status says whether the descriptor is ok, stale (it " +
				"changed since it was described), planned (described, not built yet) or missing.",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				d, err := m.GetDescriptor(ctx, key)
				return (*descriptor)(d), err
			},
		},
		{
			Verb: cli.List, Kind: "descriptor",
			Short: "List folders, files, functions and types with their descriptor status (ok, stale, planned, missing)",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&folder, "folder", "", "only what is in this folder (default the whole project)")
				f.BoolVar(&stale, "stale", false, "only what changed since it was described (--status stale)")
				f.StringSliceVar(&kinds, "kind", nil, "only these kinds: dir, file, func, type (comma-separated)")
				f.StringSliceVar(&statuses, "status", nil, "only these statuses: ok, stale, planned, missing (comma-separated)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				root, err := c.Path(folder)
				if err != nil {
					return nil, err
				}
				filter := model.DescriptorFilter{Root: root, Kinds: kinds, Statuses: statuses}
				if stale {
					filter.Statuses = append(filter.Statuses, model.StatusStale)
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				all, err := m.ListDescriptor(ctx, filter)
				return descriptorList(all), err
			},
		},
	}
}

// textOf is the descriptor text of ref: --text, with \n written as two
// characters turned into a line break (the one-line spelling graphWriter
// uses, which survives a shell), or with stdin what standard input holds.
func textOf(c *cli.CLI, ref, text string, stdin bool) (string, error) {
	body, err := c.Text(text, stdin)
	if err != nil {
		return "", err
	}
	if !stdin {
		body = gwparser.UnescapeText(body)
	}
	if strings.TrimSpace(body) == "" {
		return "", fmt.Errorf("%w: say what %s is for: --text 'text' or --stdin", model.ErrInvalid, ref)
	}
	return body, nil
}

// createFrom records every node of the graphWriter document from (a file of
// the project, fromStdin for stdin): created, or updated when it has a
// descriptor already. A document that parses only in part is recorded as far
// as it parses, and the problems are reported with the result.
func createFrom(ctx context.Context, c *cli.CLI, from string) (*recorded, error) {
	m, err := c.Miner(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := document(ctx, c, m, from)
	if err != nil {
		return nil, err
	}
	g, parseErr := graphWriter.Parse(raw)
	out := &recorded{Recorded: []string{}, Skipped: []string{}}
	if parseErr != nil {
		out.ParseErrors = parseErr.Error()
	}
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.Description) == "" {
			out.Skipped = append(out.Skipped, n.ID+" (no description)")
			continue
		}
		d := &model.Descriptor{Path: n.ID, Kind: model.NodeKind(n), Text: n.Description}
		write := m.CreateDescriptor
		if have, err := m.GetDescriptor(ctx, n.ID); err == nil && have.Status != model.StatusMissing {
			write = m.UpdateDescriptor
		}
		if _, err := write(ctx, d); err != nil {
			out.Skipped = append(out.Skipped, fmt.Sprintf("%s (%v)", n.ID, err))
			continue
		}
		out.Recorded = append(out.Recorded, n.ID)
	}
	return out, nil
}

// document is the text of the graphWriter document from: the file of the
// project, or stdin for fromStdin.
func document(ctx context.Context, c *cli.CLI, m *miner.Miner, from string) (string, error) {
	if from == fromStdin {
		b, err := io.ReadAll(c.In)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(b), nil
	}
	path, err := c.Path(from)
	if err != nil {
		return "", err
	}
	f, err := m.GetFile(ctx, path)
	if err != nil {
		return "", fmt.Errorf("read the document: %w", err)
	}
	return f.Content, nil
}

// descriptor is a descriptor as create, update and get descriptor print it.
type descriptor model.Descriptor

// String is the path, kind and status, then the text, indented.
func (d *descriptor) String() string {
	head := d.Path + " [" + d.Kind + "] (" + d.Status + ")\n"
	if d.Text == "" {
		return head
	}
	var sb strings.Builder
	sb.WriteString(head)
	for _, l := range strings.Split(d.Text, "\n") {
		sb.WriteString(strings.TrimRight("  "+l, " ") + "\n")
	}
	return sb.String()
}

// Keys is the path of d.
func (d *descriptor) Keys() []string { return []string{d.Path} }

// descriptorList is the descriptors list descriptor prints.
type descriptorList []model.Descriptor

// Columns are the columns of a listed descriptor.
func (l descriptorList) Columns() []string { return []string{"status", "kind", "path"} }

// Rows is a row per descriptor.
func (l descriptorList) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, d := range l {
		rows = append(rows, []string{d.Status, d.Kind, d.Path})
	}
	return rows
}

// Keys are the paths.
func (l descriptorList) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, d := range l {
		keys = append(keys, d.Path)
	}
	return keys
}

// recorded is what create descriptor --from did: the paths recorded, the
// nodes skipped with why, and what of the document did not parse.
type recorded struct {
	Recorded    []string `json:"recorded"`
	Skipped     []string `json:"skipped"`
	ParseErrors string   `json:"parseErrors,omitempty"`
}

// String is the count of the recorded descriptors, then a line per skipped
// node and the parse problems.
func (r *recorded) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Recorded %d descriptor(s)\n", len(r.Recorded))
	for _, s := range r.Skipped {
		sb.WriteString("skipped: " + s + "\n")
	}
	if r.ParseErrors != "" {
		sb.WriteString("parse problems: " + r.ParseErrors + "\n")
	}
	return sb.String()
}

// Keys are the recorded paths.
func (r *recorded) Keys() []string { return r.Recorded }

// deleted is what delete descriptor did: it forgot Count stored descriptors
// at or below Ref.
type deleted struct {
	Ref   string `json:"ref"`
	Count int    `json:"deleted"`
}

// String says how many descriptors were forgotten.
func (d *deleted) String() string {
	return fmt.Sprintf("deleted %d descriptor(s) of %s\n", d.Count, d.Ref)
}

// Keys is the ref.
func (d *deleted) Keys() []string { return []string{d.Ref} }
