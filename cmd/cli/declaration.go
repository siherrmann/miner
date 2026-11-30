package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/model"
)

// RefLong is what the help of a declaration command says of its key, for a
// function and a type alike.
const RefLong = "REF is a bare name (Helper) or, when that name is defined in more than one file, path:Helper " +
	"to say which one -- a bare ambiguous name is refused rather than guessed; the refusal lists every " +
	"path:Helper form to retry with."

// UpdateLong is the help of update function or update type, by kind.
func UpdateLong(kind string) string {
	return RefLong + " The new source replaces the whole " + kind + " INCLUDING the doc comment above it, so send " +
		"the comment too if it should stay (to change only the comment, use update comment). Nothing that " +
		"calls it is rewritten; --impact lists the callers first."
}

// MoveLong is the help of move function or move type, by kind.
func MoveLong(kind string) string {
	return "Removes the " + kind + " from its file and inserts it right after line --after of the file --to " +
		"(0: at the top). --to can be its own file, to reposition it, or another one, to move it across " +
		"files; either way it must exist already. " + RefLong + " Callers and imports are not rewritten; " +
		"--impact lists the callers first."
}

// SourceFlags registers --source and --stdin, the new source of update
// function and update type.
func SourceFlags(f *pflag.FlagSet, source *string, stdin *bool) {
	f.StringVar(source, "source", "", "the new source of the declaration, its doc comment included")
	f.BoolVar(stdin, "stdin", false, "read the new source from stdin")
}

// ImpactFlag registers --impact on a command that changes a declaration, with
// one wording for all.
func ImpactFlag(f *pflag.FlagSet, impact *bool) {
	f.BoolVar(impact, "impact", false, "list the callers of the declaration before changing it")
}

// NoContentFlag registers --no-content of get function and get type.
func NoContentFlag(f *pflag.FlagSet, noContent *bool) {
	f.BoolVar(noContent, "no-content", false, "show where it is without its source")
}

// MoveFlags registers --to and --after of move function and move type, both
// required: a move to the top of a file is asked for with --after 0, never by
// leaving it out.
func MoveFlags(f *pflag.FlagSet, to *string, after *int) {
	f.StringVar(to, "to", "", "the file to move it into (it must exist)")
	f.IntVar(after, "after", 0, "the line of --to to insert it after (0: at the top)")
	_ = cobra.MarkFlagRequired(f, "to") // fails only for a flag not registered
	_ = cobra.MarkFlagRequired(f, "after")
}

// maxSimilar is how many names a failed lookup offers.
const maxSimilar = 5

// Lookup is the answer to err, the failed lookup of the declaration ref of
// the node type kind ("func", "type"): a name that more than one declaration
// has is the result *Ambiguous, the refs to retry with; any other error is
// returned with what helps the next try -- the names close to ref when it
// names nothing, and a pointer at get file when ref looks like a file path
// rather than a name (the mix-up of an agent reaching for "read this whole
// file"). A name is a plain identifier in every language the index knows, a
// path has a "/" or a "."; a false hint costs one extra line on a lookup
// that failed anyway.
func Lookup(ctx context.Context, m *miner.Miner, err error, ref, kind string) (any, error) {
	var amb *model.AmbiguousError
	if errors.As(err, &amb) {
		return (*Ambiguous)(amb), nil
	}
	if errors.Is(err, model.ErrNotFound) {
		name := ref[strings.LastIndex(ref, ":")+1:]
		if similar, _ := m.ListName(ctx, model.NameFilter{Kind: kind, Like: name, Limit: maxSimilar}); len(similar) > 0 {
			err = fmt.Errorf("%w\nDid you mean: %s", err, strings.Join(similar, ", "))
		}
	}
	if strings.ContainsAny(ref[strings.LastIndex(ref, ":")+1:], "/.") {
		err = fmt.Errorf("%w\nHint: %q looks like a file path, not a name: get file reads a file by its path, get function and get type look up a declaration by name", err, ref)
	}
	return nil, err
}

// Ambiguous is a name that more than one declaration has, as a lookup prints
// it: the refs that name each.
type Ambiguous model.AmbiguousError

// String says the name is ambiguous and lists the refs to retry with.
func (a *Ambiguous) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s is ambiguous: %d declarations have this name. Give one of:\n", a.Name, len(a.Locations))
	for _, l := range a.Locations {
		sb.WriteString(" - " + l + "\n")
	}
	return sb.String()
}

// Keys are the refs to retry with.
func (a *Ambiguous) Keys() []string { return a.Locations }

// Ref is the path:Name of node, the ref that names it whatever else has the
// same name.
func Ref(node *model.Node) string {
	if node == nil {
		return ""
	}
	return node.FilePath + ":" + node.Name
}

// Declaration is a function or a type as get prints it: its source (""
// with --no-content), where it is and what it is for.
type Declaration struct {
	Ref        string            `json:"ref"`
	Source     string            `json:"source,omitempty"`
	Node       *model.Node       `json:"node"`
	Descriptor *model.Descriptor `json:"descriptor,omitempty"`
}

// Describe completes d with its descriptor, read by the path:Name of its node
// so what is shown is what update descriptor would change, and drops its
// source with noContent.
func Describe(ctx context.Context, m *miner.Miner, d *Declaration, noContent bool) (*Declaration, error) {
	desc, err := m.GetDescriptor(ctx, Ref(d.Node))
	if err != nil {
		return nil, err
	}
	d.Descriptor = desc
	if noContent {
		d.Source = ""
	}
	return d, nil
}

// String is where d is, its signature, its descriptor when the source does
// not already show it, the source (or the lines of the doc comment without
// it) and its children.
func (d *Declaration) String() string {
	n := d.Node
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %s %s in %s:%d\n", n.Type, n.Name, n.FilePath, n.Line)
	if sig := n.Metadata["Signature"]; sig != "" {
		fmt.Fprintf(&sb, " - Signature: %s\n", sig)
	}
	// A descriptor that is the doc comment is in the source already.
	switch desc := d.Descriptor; {
	case desc == nil || desc.Text == "":
		fmt.Fprintf(&sb, " - Descriptor: missing (say what it is for with: %s update comment %s)\n", Self, Ref(n))
	case d.Source == "" || desc.Source != "comment":
		fmt.Fprintf(&sb, " - Descriptor (%s):\n%s\n", desc.Status, indent(desc.Text, "   "))
	}
	if d.Source != "" {
		fmt.Fprintf(&sb, " - Content:\n%s\n", strings.TrimSuffix(d.Source, "\n"))
	} else if n.CommentStartLine != 0 {
		fmt.Fprintf(&sb, " - Docstring Lines: %d-%d\n", n.CommentStartLine, n.CommentEndLine)
	}
	if len(n.Children) > 0 {
		sb.WriteString(" - Children:\n")
		for _, child := range n.Children {
			if child.Type == "field" {
				fmt.Fprintf(&sb, "   * Field: %s %s\n", child.Name, child.Metadata["Type"])
			} else {
				fmt.Fprintf(&sb, "   * %s: %s\n", child.Type, child.Name)
			}
		}
	}
	return sb.String()
}

// Keys is the path:Name of the declaration.
func (d *Declaration) Keys() []string { return []string{Ref(d.Node)} }

// indent puts prefix before every line of s, without trailing blanks.
func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(prefix+l, " ")
	}
	return strings.Join(lines, "\n")
}

// Change is what update, delete or move of a function or type did.
//
// Parameters:
//   - Verb, Kind: what was done to which kind (function, type).
//   - Ref: the ref the command was given.
//   - Node: the declaration as it was before the change; after a move, at
//     its new place.
//   - To, After: the file and the line of it a move put it after (nil for
//     the other verbs, so a move to the top keeps its 0).
//   - Impact: with --impact, the callers of the declaration before the
//     change.
type Change struct {
	Verb   Verb        `json:"-"`
	Kind   string      `json:"-"`
	Ref    string      `json:"ref"`
	Node   *model.Node `json:"node"`
	To     string      `json:"to,omitempty"`
	After  *int        `json:"after,omitempty"`
	Impact *Callers    `json:"impact,omitempty"`
}

// NewChange is the change verb is about to make to the kind ref names, with
// the callers of ref read first when impact is set.
func NewChange(ctx context.Context, m *miner.Miner, verb Verb, kind, ref string, impact bool) (*Change, error) {
	ch := &Change{Verb: verb, Kind: kind, Ref: ref}
	if !impact {
		return ch, nil
	}
	l, err := m.ListCaller(ctx, ref)
	ch.Impact = (*Callers)(l)
	return ch, err
}

// String is the impact, framed so it reads apart from the result, and what
// was done.
func (ch *Change) String() string {
	var sb strings.Builder
	if ch.Impact != nil {
		sb.WriteString("--- Impact Analysis ---\n" + ch.Impact.String() + "-----------------------\n")
	}
	fmt.Fprintf(&sb, "%s %s %s", ch.Verb.Past(), ch.Kind, ch.Node.Name)
	if ch.After != nil {
		fmt.Fprintf(&sb, " to %s:%d (after line %d)\n", ch.Node.FilePath, ch.Node.Line, *ch.After)
	} else {
		fmt.Fprintf(&sb, " (%s:%d)\n", ch.Node.FilePath, ch.Node.Line)
	}
	return sb.String()
}

// Keys is the path:Name of the declaration, at its new place after a move.
func (ch *Change) Keys() []string { return []string{Ref(ch.Node)} }

// Callers is the callers of a function as list caller prints them, and
// update, delete and move of a function or type with --impact.
type Callers model.CallerList

// String is the target, a line per caller and a note when the callers may
// belong to more than the one function.
func (l *Callers) String() string {
	var sb strings.Builder
	if l.Target != nil {
		fmt.Fprintf(&sb, "Target: %s %s (%s:%d)\n", l.Target.Type, l.Target.Name, l.Target.FilePath, l.Target.Line)
	}
	fmt.Fprintf(&sb, "Found %d callers for %s:\n", len(l.Callers), l.Name)
	for _, c := range l.Callers {
		if c.FilePath != "" {
			fmt.Fprintf(&sb, " - %s (%s:%d)\n", c.Name, c.FilePath, c.Line)
		} else {
			fmt.Fprintf(&sb, " - %s\n", c.Name)
		}
	}
	if l.Interface != "" {
		fmt.Fprintf(&sb, "Note: %s is declared by interface %s, implemented by %s -- callers above call through that interface, reaching whichever one is instantiated\n",
			l.Name, l.Interface, strings.Join(l.Implementors, ", "))
	} else if len(l.Locations) > 1 {
		fmt.Fprintf(&sb, "Note: %d functions are named %s across different files (%s) -- callers above may belong to any of them\n",
			len(l.Locations), l.Name, strings.Join(l.Locations, ", "))
	}
	return sb.String()
}

// Keys are the names of the callers.
func (l *Callers) Keys() []string {
	keys := make([]string, 0, len(l.Callers))
	for _, c := range l.Callers {
		keys = append(keys, c.Name)
	}
	return keys
}

// Names is a list of names as list name, list function and list type print
// it.
type Names []string

// Columns is the one column of a name.
func (l Names) Columns() []string { return []string{"name"} }

// Rows is a row per name.
func (l Names) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, n := range l {
		rows = append(rows, []string{n})
	}
	return rows
}

// Keys are the names.
func (l Names) Keys() []string { return l }
