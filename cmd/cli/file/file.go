// Package file is the file resource of the command line: create, update,
// delete, get and list file, move and copy file.
package file

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

const (
	// defaultLimit is how many lines one get file shows when --limit is not
	// given.
	defaultLimit = 120
	// maxWindowBytes bounds one get file whatever --limit says, so a file of
	// long lines cannot fill the reader's context in one go. The footer says
	// where the rest starts.
	maxWindowBytes = 3500
)

// Resource is the file commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		content, to                              string
		stdin, force, seal, open, raw, recursive bool
		all, updateRefs                          bool
		from, limit                              int
		folder                                   string
		updateFlags                              *pflag.FlagSet
	)
	toFlag := func(f *pflag.FlagSet) {
		f.StringVar(&to, "to", "", "the destination path")
		_ = cobra.MarkFlagRequired(f, "to") // fails only for a flag not registered
		f.BoolVar(&force, "force", false, "replace the destination if it already exists (what was there is kept in the history)")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "file", Key: "path", Path: true,
			Short: "Create a file with --content (--stdin: read it from stdin)",
			Example: "  " + cli.Self + " create file a.go --content 'package main'\n" +
				"  " + cli.Self + " create file a.go --stdin < a.go",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&content, "content", "", "the content of the file")
				f.BoolVar(&stdin, "stdin", false, "read the content from stdin")
				f.BoolVar(&force, "force", false, "replace the file if it already exists (what was there is kept in the history)")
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
				f, err := m.CreateFile(ctx, &model.File{Path: key, Content: text, Force: force})
				return (*file)(f), err
			},
		},
		{
			Verb: cli.Update, Kind: "file", Key: "path", Path: true,
			Short: "Replace a whole file's content, exactly as given (--content or --stdin), or seal it (--seal, --open)",
			Long: "The edit a person makes in an editor: the file must exist, its content is replaced with what you " +
				"give, byte for byte -- Go source is not reformatted -- and the change is blacklist-checked, " +
				"recorded in history and reflected in the graph like any other. For an agent's edits use " +
				"`update function`, `update type` or `update line`.\n\n" +
				"--seal, with no content, makes the file read-only: every command that would change it refuses. " +
				"Only --open lifts the seal again. Both are recorded in the history.",
			Flags: func(f *pflag.FlagSet) {
				updateFlags = f
				f.StringVar(&content, "content", "", "the new content of the file")
				f.BoolVar(&stdin, "stdin", false, "read the new content from stdin")
				f.BoolVar(&seal, "seal", false, "seal the file: every command that would change it refuses")
				f.BoolVar(&open, "open", false, "lift the seal of the file")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				f, err := updateOf(c, key, content, stdin, seal, open, updateFlags.Changed("content"))
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				out, err := m.UpdateFile(ctx, f)
				return (*file)(out), err
			},
		},
		{
			Verb: cli.Delete, Kind: "file", Key: "path", Path: true,
			Short: "Delete a file and its declarations from the index",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				return nil, m.DeleteFile(ctx, key)
			},
		},
		{
			Verb: cli.Get, Kind: "file", Key: "path", Path: true,
			Short: "Read a file with line numbers, one window at a time (cat for agents)",
			Long: "Read a file. Every line is prefixed with its line number (`  12 | text`), because the commands " +
				"that edit by position (`create line`, `delete line`) take line numbers; --raw prints the text alone.\n\n" +
				"A long file is read in windows: --from is the first line (default 1) and --limit how many lines " +
				"(default 120, and never more than about 3.5 KB). The last line says whether there is more and " +
				"gives the exact command that reads the next window.",
			Flags: func(f *pflag.FlagSet) {
				f.BoolVar(&raw, "raw", false, "print the text without line numbers")
				f.IntVar(&from, "from", 0, "first line to show (default 1)")
				f.IntVar(&limit, "limit", 0, "how many lines to show (default 120)")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				if from < 0 || limit < 0 {
					return nil, fmt.Errorf("%w: --from and --limit must not be negative", model.ErrInvalid)
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				f, err := m.GetFile(ctx, key)
				if err != nil {
					return nil, err
				}
				w := windowOf(f.Path, f.Content, from, limit)
				if w.Total > 0 && w.From > w.Total {
					return nil, fmt.Errorf("%w: --from %d is past the end: the file has %d lines. Read the last window with: %s get file %s --from %d",
						model.ErrInvalid, from, w.Total, cli.Self, f.Path, max(1, w.Total-defaultLimit+1))
				}
				w.raw = raw
				return w, nil
			},
		},
		{
			Verb: cli.List, Kind: "file",
			Short: "List the files of a folder (--folder, default the project root; -r: below it too)",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&folder, "folder", "", "the folder to list (default the project root)")
				f.BoolVarP(&recursive, "recursive", "r", false, "list the files below the folder too")
				f.BoolVar(&all, "all", false, "every file the store holds, also those the index leaves out (.gitignore, .minerignore, the default skipped folders)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				dir, err := c.Path(folder)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				files, err := m.ListFile(ctx, model.FileFilter{Folder: dir, Recursive: recursive, All: all})
				return fileList(files), err
			},
		},
		{
			Verb: cli.Move, Kind: "file", Key: "src", Path: true,
			Short: "Move or rename a file (--to), rewriting the references to it",
			Flags: func(f *pflag.FlagSet) {
				toFlag(f)
				f.BoolVar(&updateRefs, "update-refs", true, "rewrite other files' references to the old path, best effort")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				dst, err := c.Path(to)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				rewritten, err := m.MoveFile(ctx, key, dst, model.MoveOptions{Force: force, UpdateRefs: updateRefs})
				return &moved{Verb: cli.Move, From: key, To: dst, Rewritten: rewritten}, err
			},
		},
		{
			Verb: cli.Copy, Kind: "file", Key: "src", Path: true,
			Short: "Copy a file (--to)",
			Flags: toFlag,
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				dst, err := c.Path(to)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				err = m.CopyFile(ctx, key, dst, model.CopyOptions{Force: force})
				return &moved{Verb: cli.Copy, From: key, To: dst}, err
			},
		},
	}
}

// updateOf is the file update file asks for: the new content (--content,
// given even empty, or --stdin) or the seal (--seal, --open), exactly one.
func updateOf(c *cli.CLI, path, content string, stdin, seal, open, contentGiven bool) (*model.File, error) {
	switch {
	case seal && open:
		return nil, fmt.Errorf("%w: give --seal or --open, not both", model.ErrInvalid)
	case (seal || open) && (contentGiven || stdin):
		return nil, fmt.Errorf("%w: --seal and --open change the seal of %s, not its content: give no content", model.ErrInvalid, path)
	case seal:
		return &model.File{Path: path, Seal: model.SealSealed}, nil
	case open:
		return &model.File{Path: path, Seal: model.SealOpen}, nil
	case !contentGiven && !stdin:
		return nil, fmt.Errorf("%w: give the new content: --content or --stdin", model.ErrInvalid)
	}
	text, err := c.Text(content, stdin)
	if err != nil {
		return nil, err
	}
	return &model.File{Path: path, Content: text}, nil
}

// file is a file as create and update file print it.
type file model.File

// Columns are the columns of a file.
func (f *file) Columns() []string { return []string{"path", "size", "seal"} }

// Rows is the one row of f.
func (f *file) Rows() [][]string {
	return [][]string{{f.Path, strconv.FormatInt(f.Size, 10), f.Seal}}
}

// Keys is the path of f.
func (f *file) Keys() []string { return []string{f.Path} }

// fileList is the files list file prints.
type fileList []model.File

// Columns are the columns of a listed file.
func (l fileList) Columns() []string { return []string{"path", "size", "describable"} }

// Rows is a row per file.
func (l fileList) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, f := range l {
		rows = append(rows, []string{f.Path, strconv.FormatInt(f.Size, 10), strconv.FormatBool(f.Describable)})
	}
	return rows
}

// Keys are the paths.
func (l fileList) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, f := range l {
		keys = append(keys, f.Path)
	}
	return keys
}

// moved is what move and copy file did: the file From is now (also) at To,
// and the files whose references to it were rewritten.
type moved struct {
	Verb      cli.Verb `json:"-"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Rewritten []string `json:"rewritten,omitempty"`
}

// String says what was moved or copied where and which references changed.
func (m *moved) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s file %s to %s\n", m.Verb.Past(), m.From, m.To)
	if len(m.Rewritten) > 0 {
		fmt.Fprintf(&sb, "updated the references to it in %d file(s):\n", len(m.Rewritten))
		for _, p := range m.Rewritten {
			sb.WriteString("  " + p + "\n")
		}
	}
	return sb.String()
}

// Keys is the destination.
func (m *moved) Keys() []string { return []string{m.To} }

// window is the part of a file one get file shows.
//
// Parameters:
//   - From, To: the 1-based numbers of the first and last line shown; To <
//     From when nothing is shown.
//   - Total: the lines of the whole file.
//   - Next: the command that reads the next window, "" at the end.
type window struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	From    int    `json:"from"`
	To      int    `json:"to"`
	Total   int    `json:"total"`
	Next    string `json:"next,omitempty"`

	lines []string
	// width is the digits of the largest line number of the file.
	width int
	// raw prints the lines without their numbers.
	raw bool
}

// windowOf is the window of the file path with text that starts at line from
// (0 or 1 = the top) and holds at most limit lines (0 = the default), cut
// earlier when it would pass maxWindowBytes. At least one line is always
// shown. A file's final newline does not create a numbered empty line after
// it.
func windowOf(path, text string, from, limit int) *window {
	w := &window{Path: path}
	if text == "" {
		return w
	}
	all := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	w.Total, w.width = len(all), len(strconv.Itoa(len(all)))
	from = max(from, 1)
	if limit <= 0 {
		limit = defaultLimit
	}
	w.From, w.To = from, from-1
	bytes := 0
	for i := from - 1; i < len(all) && len(w.lines) < limit; i++ {
		l := strings.TrimSuffix(all[i], "\r")
		if len(w.lines) > 0 && bytes+len(l)+1 > maxWindowBytes {
			break
		}
		w.lines = append(w.lines, l)
		bytes += len(l) + 1
		w.To = i + 1
	}
	w.Content = strings.Join(w.lines, "\n")
	if w.To < w.Total {
		w.Next = fmt.Sprintf("%s get file %s --from %d --limit %d", cli.Self, path, w.To+1, defaultLimit)
	}
	return w
}

// String is the window between a header and a footer that says what is left
// and how to read it.
func (w *window) String() string {
	if w.Total == 0 {
		return fmt.Sprintf("--- File: %s (empty) ---\n", w.Path)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- File: %s (lines %d-%d of %d) ---\n", w.Path, w.From, w.To, w.Total)
	for i, l := range w.lines {
		if w.raw {
			sb.WriteString(l + "\n")
			continue
		}
		fmt.Fprintf(&sb, "%*d | %s\n", w.width, w.From+i, l)
	}
	if w.Next != "" {
		fmt.Fprintf(&sb, "--- more: %d lines left. Next: %s -- or list the declarations with: %s list symbol --file %s ---\n", w.Total-w.To, w.Next, cli.Self, w.Path)
	} else {
		fmt.Fprintf(&sb, "--- end of file (%d lines) ---\n", w.Total)
	}
	return sb.String()
}

// Keys is the path of the file.
func (w *window) Keys() []string { return []string{w.Path} }
