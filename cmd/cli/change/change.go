// Package change is the change resource of the command line: get and list
// change, the changes every command records in the history, and revert
// change, which undoes one.
package change

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// timeLayout is how the time of a change prints.
const timeLayout = "2006-01-02 15:04:05"

// Resource is the change commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		file, since string
		after       int64
		diff        bool
	)
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "change", Key: "seq",
			Short:   "Show one recorded change with its content before and after, like git show",
			Example: "  " + cli.Self + " get change 42",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				seq, err := seqOf(key)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				rec, err := m.GetChange(ctx, seq)
				if err != nil {
					return nil, err
				}
				return &change{Change: *rec}, nil
			},
		},
		{
			Verb: cli.List, Kind: "change",
			Short: "List the recorded changes in order (--file: only those of one file, --since: only those after a marker)",
			Long: "Every change a command makes is recorded in the history. --since <marker | seq> lists only the changes " +
				"after that point (a marker of create marker, or a sequence number, as revert marker takes it): what " +
				"changed since the snapshot, rather than the whole history; --after takes the sequence number alone. " +
				"--file narrows the changes to that file (a change counts when the file was its source or its " +
				"destination). --diff adds each listed change's unified diff (additions, deletions, patch).",
			Example: "  " + cli.Self + " list change\n" +
				"  " + cli.Self + " list change --file core/agent/run.go\n" +
				"  " + cli.Self + " list change --since before-refactor --diff",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&file, "file", "", "only the changes of this file")
				f.Int64Var(&after, "after", 0, "only the changes after this sequence number")
				f.StringVar(&since, "since", "", "only the changes after this marker name or sequence number (see create marker)")
				f.BoolVar(&diff, "diff", false, "include each change's unified diff (additions, deletions, patch)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				path, err := c.Path(file)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				if after, err = afterOf(ctx, m, since, after); err != nil {
					return nil, err
				}
				recs, err := m.ListChange(ctx, model.ChangeFilter{Path: path, After: after})
				if err != nil {
					return nil, err
				}
				l := changeList{changes: make([]change, 0, len(recs)), diff: diff}
				for _, rec := range recs {
					ch := change{Change: rec}
					if diff {
						ch.Additions, ch.Deletions, ch.Patch = rec.Diff()
					}
					l.changes = append(l.changes, ch)
				}
				return l, nil
			},
		},
		{
			Verb: cli.Revert, Kind: "change", Key: "seq",
			Short:   "Undo one recorded change (only the latest change to its file; revert marker for anything older)",
			Example: "  " + cli.Self + " revert change 42",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				seq, err := seqOf(key)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				path, err := m.RevertChange(ctx, seq)
				return &reverted{Seq: seq, Path: path}, err
			},
		},
	}
}

// seqOf is the sequence number key names.
func seqOf(key string) (int64, error) {
	seq, err := strconv.ParseInt(key, 10, 64)
	if err != nil || seq <= 0 {
		return 0, fmt.Errorf("%w: %q is no sequence number (see list change)", model.ErrInvalid, key)
	}
	return seq, nil
}

// afterOf is the sequence number list change starts after: the one since
// names (a marker, or a sequence number itself), or else after. Giving both
// is an error.
func afterOf(ctx context.Context, m *miner.Miner, since string, after int64) (int64, error) {
	switch {
	case since == "":
		return after, nil
	case after != 0:
		return 0, fmt.Errorf("%w: give --since or --after, not both", model.ErrInvalid)
	}
	mk, err := m.GetMarker(ctx, since)
	if err != nil {
		return 0, fmt.Errorf("--since: %w (list marker lists them)", err)
	}
	return mk.Seq, nil
}

// change is one recorded change as get and list change print it; list change
// --diff fills its diff.
type change struct {
	model.Change
	Additions int    `json:"additions,omitempty"`
	Deletions int    `json:"deletions,omitempty"`
	Patch     string `json:"patch,omitempty"`
}

// String is the change with its content before and after.
func (ch *change) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "#%d %s %s", ch.Seq, ch.Op, ch.Path)
	if ch.DestPath != "" {
		fmt.Fprintf(&sb, " -> %s", ch.DestPath)
	}
	fmt.Fprintf(&sb, "\n%s -- %s\n", ch.Timestamp.Format(timeLayout), ch.Note)
	sb.WriteString("--- before ---\n" + ch.OldContent + "\n--- after ---\n" + ch.NewContent + "\n")
	return sb.String()
}

// Keys is the sequence number of ch.
func (ch *change) Keys() []string { return []string{strconv.FormatInt(ch.Seq, 10)} }

// changeList is the changes list change prints, with diff their patches too.
type changeList struct {
	changes []change
	diff    bool
}

// MarshalJSON is the changes of l as one JSON array.
func (l changeList) MarshalJSON() ([]byte, error) { return json.Marshal(l.changes) }

// String is a line per change, with diff each followed by its patch.
func (l changeList) String() string {
	if len(l.changes) == 0 {
		return "No changes recorded.\n"
	}
	var sb strings.Builder
	for _, ch := range l.changes {
		if ch.DestPath != "" {
			fmt.Fprintf(&sb, "#%d  %-6s %s -> %s  (%s)  %s\n", ch.Seq, ch.Op, ch.Path, ch.DestPath, ch.Timestamp.Format(timeLayout), ch.Note)
		} else {
			fmt.Fprintf(&sb, "#%d  %-6s %s  (%s)  %s\n", ch.Seq, ch.Op, ch.Path, ch.Timestamp.Format(timeLayout), ch.Note)
		}
		if l.diff {
			sb.WriteString(ch.Patch)
		}
	}
	return sb.String()
}

// Keys are the sequence numbers.
func (l changeList) Keys() []string {
	keys := make([]string, 0, len(l.changes))
	for _, ch := range l.changes {
		keys = append(keys, strconv.FormatInt(ch.Seq, 10))
	}
	return keys
}

// reverted is what revert change did: it undid the change Seq of the file
// Path.
type reverted struct {
	Seq  int64  `json:"reverted"`
	Path string `json:"path"`
}

// String says which change of which file was undone.
func (r *reverted) String() string { return fmt.Sprintf("reverted change #%d to %s", r.Seq, r.Path) }

// Keys is the file the change was undone in.
func (r *reverted) Keys() []string { return []string{r.Path} }
