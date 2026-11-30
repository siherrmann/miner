// Package tree is the tree resource of the command line: get tree shows the
// project's structure in one view, the folders and files below a folder,
// each with what it is for.
package tree

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/graphWriter"
	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the tree commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		root          string
		depth, budget int
		symbols, doc  bool
	)
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "tree",
			Short: "Show the project's structure in one view: the folders and files below --root, each with what it is for",
			Long: "Unlike get graph (one level of who calls whom), this shows what is where and what each part is " +
				"for, several levels at once. Each entry is followed by its descriptor; (missing descriptor), " +
				"(stale) and (planned) mark the ones nobody has described, that changed since they were, and that " +
				"are designed but not written yet.\n\n" +
				"--budget caps the size of the outline in bytes: when the outline at --depth is larger, the depth " +
				"is narrowed (--depth, then --depth-1, ... down to 0) until it fits, and if even depth 0 does not " +
				"fit, the outline is cut at the last line before the budget. --string prints the tree as a " +
				"graphWriter document instead, which create descriptor --from reads back; --budget does not apply " +
				"to it nor to -o json.",
			Example: "  " + cli.Self + " get tree --depth 1\n" +
				"  " + cli.Self + " get tree --root core --symbols --budget 4000",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&root, "root", ".", "the folder to start from")
				f.IntVar(&depth, "depth", 2, "folder levels below --root to show (-1: no limit)")
				f.BoolVar(&symbols, "symbols", false, "include each file's functions and types")
				f.IntVar(&budget, "budget", 0, "cap the outline's size in bytes, narrowing the depth and then cutting to fit (0: no limit)")
				f.BoolVar(&doc, "string", false, "print the tree as a graphWriter document")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				r, err := c.Path(root)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				get := func(depth int) (gwmodel.Graph, error) {
					return m.GetTree(ctx, model.TreeFilter{Root: r, Depth: depth, Symbols: symbols})
				}
				if doc || budget <= 0 || c.Output != cli.OutputTable {
					g, err := get(depth)
					return &view{Graph: g, doc: doc, outline: outline(g)}, err
				}
				// Narrow the depth one step at a time until the outline fits,
				// and cut the last try at a line if depth 0 still does not.
				var v *view
				for _, d := range depths(depth) {
					g, err := get(d)
					if err != nil {
						return nil, err
					}
					v = &view{Graph: g, outline: strings.TrimRight(outline(g), "\n")}
					if len(v.outline) <= budget {
						return v, nil
					}
				}
				v.outline = cut(v.outline, budget)
				return v, nil
			},
		},
	}
}

// depths are the depths get tree tries to fit --budget: start, start-1, ...,
// 0. A start of 0 or below (-1 is no limit) has nowhere shallower to go and
// is tried once; only the cut can still shrink it.
func depths(start int) []int {
	if start <= 0 {
		return []int{start}
	}
	seq := make([]int, 0, start+1)
	for d := start; d >= 0; d-- {
		seq = append(seq, d)
	}
	return seq
}

// cut cuts s to at most n bytes, at the last line break before the cut so no
// line is split, and marks the cut with "...".
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	c := s[:n]
	if i := strings.LastIndex(c, "\n"); i > 0 {
		c = c[:i]
	}
	return c + "\n..."
}

// outline is the tree g as an indented outline, every descriptor under its
// entry: the shape a person, or a model, reads a project's structure in.
func outline(g gwmodel.Graph) string {
	depthOf := func(id string) int {
		n := 0
		for p := id; ; n++ {
			i := strings.LastIndexAny(p, "/:")
			if i == -1 {
				return n
			}
			p = p[:i]
		}
	}
	base := 0
	if len(g.Nodes) > 0 {
		base = depthOf(g.Nodes[0].ID)
	}
	var sb strings.Builder
	for _, n := range g.Nodes {
		pad := strings.Repeat("  ", depthOf(n.ID)-base)
		if n.ID == "." {
			pad = ""
		} else if g.Attributes[model.AttrRoot] == "." {
			pad = strings.Repeat("  ", depthOf(n.ID)+1-base)
		}
		name := n.Attributes[model.AttrName]
		if n.Attributes[model.AttrKind] == model.KindDir && n.ID != "." {
			name += "/"
		}
		status := ""
		if s := n.Attributes[model.AttrStatus]; s != "" && s != model.StatusOK {
			if s == model.StatusMissing {
				s = "missing descriptor"
			}
			status = " (" + s + ")"
		}
		fmt.Fprintf(&sb, "%s%s%s\n", pad, name, status)
		for _, line := range strings.Split(n.Description, "\n") {
			if line != "" {
				fmt.Fprintf(&sb, "%s  : %s\n", pad, line)
			}
		}
	}
	return sb.String()
}

// view is the tree get tree prints: its JSON is the tree, its text the
// outline (fitted to --budget) or, with doc, the graphWriter document.
type view struct {
	gwmodel.Graph
	doc     bool
	outline string
}

// String is the graphWriter document with doc, else the outline.
func (v *view) String() string {
	if v.doc {
		return graphWriter.Write(v.Graph)
	}
	return v.outline
}

// Keys are the ids of the entries.
func (v *view) Keys() []string {
	keys := make([]string, 0, len(v.Nodes))
	for _, n := range v.Nodes {
		keys = append(keys, n.ID)
	}
	return keys
}
