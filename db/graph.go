package db

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/siherrmann/miner/model"
)

// graphNoiseDirs are directories an architecture graph never descends into
// or counts. Deliberately a superset of cmd/list's own noiseDefaults (kept
// as its own small copy rather than an import across package boundaries for
// one shared map) -- a diagram meant to show a project's own structure has
// even less use for miner's/coder's own bookkeeping dirs than a raw file
// listing does.
var graphNoiseDirs = NewIgnoreSet(true)

// newNode builds one graph-view gwmodel.Node, folding name/kind/weight/
// external into Attributes under the constants above.
func newNode(id, name, kind string, weight int, external bool) gwmodel.Node {
	attrs := map[string]string{
		model.AttrName:   name,
		model.AttrKind:   kind,
		model.AttrWeight: strconv.Itoa(weight),
	}
	if external {
		attrs[model.AttrExternal] = "true"
	}
	return gwmodel.Node{ID: id, Attributes: attrs}
}

// newEdge builds one graph-view gwmodel.Edge, folding weight/approximate/
// iface into Attributes under the constants above. iface is "" for an
// ordinary edge; non-empty names the interface explainingInterface found
// for an Approximate one.
func newEdge(source, target string, weight int, approximate bool, iface string) gwmodel.Edge {
	attrs := map[string]string{model.AttrWeight: strconv.Itoa(weight)}
	if approximate {
		attrs[model.AttrApproximate] = "true"
	}
	if iface != "" {
		attrs[model.AttrInterface] = iface
	}
	return gwmodel.Edge{From: source, To: target, Attributes: attrs}
}

// GetGraph builds one architecture-graph view for root, at level:
//
//   - "dir" (the default): root's immediate subdirectories, sized by symbol
//     count and connected by calls aggregated up via callTarget.
//   - "file": the files directly inside root, same sizing/aggregation.
//   - "symbol": root is either a bare file (every symbol it declares, and
//     the calls between them -- "every function in this architectural
//     block") or a "file:Name" ref, same shape resolveNode accepts, for one
//     specific symbol's own direct callers and callees -- see graph_symbol.go.
//
// The returned GetGraph's Root/Level are graph-level Attributes (model.AttrRoot/
// model.AttrLevel), not dedicated fields -- see the Attr* constants above.
func (db *DB) GetGraph(ctx context.Context, root, level string) (gwmodel.Graph, error) {
	g, err := db.graph(ctx, root, level)
	if err != nil {
		return g, err
	}
	db.describeNodes(ctx, &g)
	return g, nil
}

// describeNodes gives every node of g its descriptor: the text as the node's
// Description and how far it can be trusted as an model.AttrStatus attribute. A
// node with nothing to say is marked "missing" -- the mark is what lets a
// reader (a person looking at the diagram, a model choosing where to look)
// tell "nobody wrote this down" from "this is what it does".
func (db *DB) describeNodes(ctx context.Context, g *gwmodel.Graph) {
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if model.NodeExternal(*n) {
			continue
		}
		d, err := db.GetDescriptor(ctx, n.ID)
		if err != nil {
			continue
		}
		n.Description = d.Text
		n.Attributes[model.AttrStatus] = d.Status
	}
}

// graph is Graph without the descriptors.
func (db *DB) graph(ctx context.Context, root, level string) (gwmodel.Graph, error) {
	if level == "" {
		level = "dir"
	}
	if level == "symbol" {
		return db.symbolGraph(ctx, root)
	}
	if level != "dir" && level != "file" {
		return gwmodel.Graph{}, fmt.Errorf("unknown graph level %q (want \"dir\", \"file\", or \"symbol\")", level)
	}

	root = filepath.Clean(root)
	children, err := db.graphChildren(ctx, root, level)
	if err != nil {
		return gwmodel.Graph{}, err
	}
	childSet := make(map[string]bool, len(children))
	for _, c := range children {
		childSet[c] = true
	}
	// owner maps any path (a node's FilePath, or a resolved import
	// directory) to whichever of children it falls under, or "" if it
	// falls under none of them -- the one place both node weights and edge
	// endpoints get attributed to a bubble, so they can never disagree.
	owner := func(path string) string {
		id := graphOwner(root, level, path)
		if childSet[id] {
			return id
		}
		return ""
	}

	db.hydrateAllNodes()
	weight := make(map[string]int, len(children))
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if id := owner(n.FilePath); id != "" {
				weight[id]++
			}
		}
	}

	nodes := make([]gwmodel.Node, 0, len(children))
	for _, c := range children {
		nodes = append(nodes, newNode(c, filepath.Base(c), level, weight[c], false))
	}

	edges := db.graphEdges(ctx, level, owner)
	// Boundary nodes/edges: what calls into this scope from outside it, or
	// out of it, that graphEdges itself never sees (it only ever looks at
	// two of Root's own children at a time) -- see graphBoundary's own
	// doc comment. Root == "." has no "outside" to speak of, so this is a
	// no-op for the top-level view -- exactly where it isn't needed, since
	// nothing is hidden yet at that zoom level.
	extNodes, extEdges := db.graphBoundary(ctx, root, level, childSet, owner)
	nodes = append(nodes, extNodes...)
	edges = append(edges, extEdges...)

	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	return gwmodel.Graph{
		Attributes: map[string]string{model.AttrRoot: root, model.AttrLevel: level},
		Nodes:      nodes,
		Edges:      edges,
	}, nil
}

// graphChildren lists root's immediate subdirectories (level "dir", noise
// dirs excluded) or the files directly inside it (level "file"), from the
// store, but builds every child ID from root exactly as given, so IDs read
// the way FilePath does everywhere else.
func (db *DB) graphChildren(ctx context.Context, root, level string) ([]string, error) {
	entries, err := db.Layout.Store.List(ctx, storePath(root), false)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", root, err)
	}

	var children []string
	for _, e := range entries {
		if level == "file" {
			if !e.Dir {
				children = append(children, path.Join(root, e.Name()))
			}
			continue
		}
		if e.Dir && !graphNoiseDirs[e.Name()] {
			children = append(children, path.Join(root, e.Name()))
		}
	}
	return children, nil
}

// graphOwner returns the candidate GraphNode ID path belongs to at level,
// without checking whether that ID is actually one of this scope's
// children (Graph's owner closure does that). path is usually a file, but
// at level "dir" it may also be a resolved import directory -- the dir
// branch below only ever looks at path's first segment relative to root, so
// it works for either.
func graphOwner(root, level, path string) string {
	if level == "file" {
		if filepath.Dir(path) == root {
			return filepath.ToSlash(filepath.Join(root, filepath.Base(path)))
		}
		return ""
	}

	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if i := strings.Index(rel, "/"); i != -1 {
		rel = rel[:i]
	} else if rel == "." {
		return "" // path *is* root
	}
	return filepath.ToSlash(filepath.Join(root, rel)) // graph IDs are slash paths on every platform
}

// sourceFileFor returns the file a bare function name is defined in --
// picking arbitrarily (the first indexed occurrence) when name is itself
// ambiguous (defined in more than one file, e.g. several types' own
// same-named method satisfying one interface). That's no less precise than
// the historical bare-name-only matching this whole feature replaces (see
// callTarget's doc comment), and graphEdges no longer treats the pick
// itself as a reason to distrust an otherwise-exact target resolution --
// see its own comment on why that used to over-flag roughly a quarter of
// genuinely exact edges as Approximate on a real, interface-heavy codebase.
func (db *DB) sourceFileFor(name string) string {
	nodes := db.nodesNamed(name)
	if len(nodes) == 0 {
		return ""
	}
	return nodes[0].FilePath
}

// graphEdges aggregates every "calls" edge into this scope's level, via
// callTarget for an exact source/target when possible and the historical
// global bare-name spread (flagged Approximate) when not. Edges into
// External targets (stdlib/3rd-party imports) are dropped: an architecture
// graph is about this project's own internal structure, not its
// dependencies' names.
func (db *DB) graphEdges(ctx context.Context, level string, owner func(string) string) []gwmodel.Edge {
	type key struct{ src, dst string }
	weight := make(map[key]int)
	approx := make(map[key]bool)
	iface := make(map[key]string)
	add := func(src, dst string, isApprox bool, explain string) {
		if src == "" || dst == "" || src == dst {
			return
		}
		k := key{src, dst}
		weight[k]++
		if isApprox {
			approx[k] = true
		}
		if explain != "" {
			iface[k] = explain
		}
	}

	for _, e := range db.edges {
		if e.Type != "calls" {
			continue
		}
		srcFile := db.sourceFileFor(e.Source)
		srcOwner := owner(srcFile)
		if srcOwner == "" {
			continue
		}

		resolved := db.callTarget(ctx, e, srcFile)
		switch {
		case resolved.External:
			// dropped -- see doc comment above.
		case level == "dir" && resolved.TargetDir != "":
			// e.Source's bare name possibly having more than one
			// definition (srcFile is then a pick among several candidates,
			// not a certainty) deliberately does NOT force this Approximate:
			// it was tried here before and measured -- on a real,
			// interface-heavy codebase (several types sharing method names
			// like Init/Close/Run to satisfy one interface) it force-flagged
			// roughly a quarter of *exactly resolved* edges as Approximate
			// for no reason connected to the target resolution's own
			// accuracy. The target is still exactly resolved regardless of
			// which of Source's same-named candidates srcFile actually was
			// -- same-named methods overwhelmingly live in the same
			// package/directory as each other (that's what "implements a
			// shared interface" looks like on disk), so a wrong pick among
			// them rarely changes which directory this edge belongs to.
			add(srcOwner, owner(resolved.TargetDir), false, "")
		case resolved.TargetFile != "":
			add(srcOwner, owner(resolved.TargetFile), false, "")
		default:
			// Rule 5: nothing resolved this exactly (or, at level "file",
			// resolution only got as far as a directory) -- spread across
			// every *distinct owner* (not every candidate node) that
			// defines this bare name, flagged Approximate. Deduplicating
			// by owner, not by node, is what keeps this honest: measured
			// on a real codebase where several backends each implement
			// their own same-named interface method (Free, Close, Init,
			// ...), a single ambiguous call site was contributing one
			// weight unit *per implementation* -- one driver.Free() call
			// against 11 backends each defining their own Free() inflated
			// one real call site into a reported weight of 11, for that
			// call site alone. One call site now costs at most one weight
			// unit per plausible destination owner, however many same-
			// directory implementations happen to share that owner.
			seen := make(map[string]bool)
			for _, n := range db.nodesNamed(e.Target) {
				dst := owner(n.FilePath)
				if dst == "" || seen[dst] {
					continue
				}
				seen[dst] = true
				add(srcOwner, dst, true, resolved.Interface)
			}
		}
	}

	edges := make([]gwmodel.Edge, 0, len(weight))
	for k, w := range weight {
		edges = append(edges, newEdge(k.src, k.dst, w, approx[k], iface[k]))
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges
}
