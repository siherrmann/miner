// Package graph is the graph resource of the command line: get graph shows
// one level of the architecture graph, the children of a folder (or the
// symbols of a file) sized and connected by the calls between them.
package graph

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

// Resource is the graph commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		root, level string
		doc         bool
	)
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "graph",
			Short: "Show one level of the architecture graph: the children of --root (at --level symbol its symbols), sized and connected by calls",
			Long: "--level dir shows the folders in --root, file the files directly in it, symbol the symbols of the " +
				"file --root or, for a path:Name --root, that symbol's callers and callees. Every node is sized " +
				"(symbols, or lines at level symbol) and every edge counts the calls it stands for. --string prints " +
				"the graph as a graphWriter document instead of the summary; -o json prints the graph itself.",
			Example: "  " + cli.Self + " get graph\n" +
				"  " + cli.Self + " get graph --root core --level file\n" +
				"  " + cli.Self + " get graph --root core/agent/run.go:Run --level symbol --string",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&root, "root", ".", "the folder to graph (levels dir and file), or a file or path:Name (level symbol)")
				f.StringVar(&level, "level", "dir", "dir (the folders in --root), file (the files directly in --root) or symbol (the symbols of --root, or the callers and callees of a path:Name --root)")
				f.BoolVar(&doc, "string", false, "print the graph as a graphWriter document")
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
				g, err := m.GetGraph(ctx, model.GraphFilter{Root: r, Level: level})
				return &view{Graph: g, doc: doc}, err
			},
		},
	}
}

// view is the graph get graph prints: its JSON is the graph, its text the
// summary or, with doc, the graphWriter document.
type view struct {
	gwmodel.Graph
	doc bool
}

// String is the graphWriter document with doc, else the summary: the root
// and level, a line per node with its kind and size, a line per edge with
// its calls and why it is only approximate.
func (v *view) String() string {
	if v.doc {
		return graphWriter.Write(v.Graph)
	}
	level := v.Attributes[model.AttrLevel]
	unit := "symbols"
	if level == model.GraphLevelSymbol {
		unit = "lines"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s (level=%s): %d nodes, %d edges\n", v.Attributes[model.AttrRoot], level, len(v.Nodes), len(v.Edges))
	for _, n := range v.Nodes {
		fmt.Fprintf(&sb, " - %s [%s] (%d %s)\n", n.ID, model.NodeKind(n), model.NodeWeight(n), unit)
	}
	for _, e := range v.Edges {
		note := ""
		if iface := model.EdgeInterface(e); iface != "" {
			note = " (via interface " + iface + ")"
		} else if model.EdgeApproximate(e) {
			note = " (approximate)"
		}
		fmt.Fprintf(&sb, "   %s -> %s (%d calls)%s\n", e.From, e.To, model.EdgeWeight(e), note)
	}
	return sb.String()
}

// Keys are the ids of the nodes.
func (v *view) Keys() []string {
	keys := make([]string, 0, len(v.Nodes))
	for _, n := range v.Nodes {
		keys = append(keys, n.ID)
	}
	return keys
}
