package db

import (
	"context"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"

	gwmodel "github.com/siherrmann/graphWriter/model"
)

// symbolGraph implements Graph's level "symbol" -- see its doc comment for
// the two shapes root can take.
func (db *DB) symbolGraph(ctx context.Context, root string) (gwmodel.Graph, error) {
	if idx := strings.LastIndex(root, ":"); idx != -1 {
		return db.symbolNeighborhood(root[:idx], root[idx+1:])
	}
	return db.fileSymbolGraph(ctx, root)
}

// weightFromLines sizes a symbol-level GraphNode by its line count -- unlike
// dir/file levels (sized by how many symbols they contain), there's nothing
// smaller than a symbol to count here, so LOC is the closest stand-in for
// "how much is in this one."
func weightFromLines(startLine, endLine int) int {
	if w := endLine - startLine + 1; w > 0 {
		return w
	}
	return 1
}

// symbolWeight is the number of lines a symbol spans, at least one.
func symbolWeight(n *model.Node) int { return weightFromLines(n.Line, n.EndLine) }

// fileSymbolGraph returns every symbol file declares (via Outline) plus the
// calls between them -- "every function in this architectural block," at a
// glance. Deliberately scoped to calls *within* file: a symbol's calls
// leaving the file are exactly what symbolNeighborhood is for, one drill-in
// further, rather than cluttering this view with every function's external
// dependencies at once.
func (db *DB) fileSymbolGraph(ctx context.Context, file string) (gwmodel.Graph, error) {
	outline := db.ListSymbol(ctx, file)

	ids := make(map[string]string, len(outline)) // bare name -> "file:Name"
	nodes := make([]gwmodel.Node, 0, len(outline))
	for _, s := range outline {
		id := file + ":" + s.Name
		ids[s.Name] = id
		nodes = append(nodes, newNode(id, s.Name, s.Type, weightFromLines(s.Line, s.EndLine), false))
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	type key struct{ src, dst string }
	weight := make(map[key]int)
	for _, e := range db.edges {
		if e.Type != "calls" {
			continue
		}
		src, srcOK := ids[e.Source]
		dst, dstOK := ids[e.Target]
		if !srcOK || !dstOK || src == dst {
			continue // only calls between two symbols this file itself declares
		}
		weight[key{src, dst}]++
	}
	edges := make([]gwmodel.Edge, 0, len(weight))
	for k, w := range weight {
		edges = append(edges, newEdge(k.src, k.dst, w, false, ""))
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	return gwmodel.Graph{
		Attributes: map[string]string{model.AttrRoot: file, model.AttrLevel: "symbol"},
		Nodes:      nodes,
		Edges:      edges,
	}, nil
}

// symbolNeighborhood returns one specific symbol (file:name) plus its
// direct callers and callees -- the project-wide "function view" one drill
// deeper than fileSymbolGraph: not everything in the block, just this one
// function's own immediate relationships, wherever in the project they are.
func (db *DB) symbolNeighborhood(file, name string) (gwmodel.Graph, error) {
	center, err := db.resolveNode(file + ":" + name)
	if err != nil {
		return gwmodel.Graph{}, err
	}
	centerID := file + ":" + name

	nodes := []gwmodel.Node{newNode(centerID, name, center.Type, symbolWeight(center), false)}
	var edges []gwmodel.Edge
	seen := map[string]bool{centerID: true}

	addNeighbor := func(peer *model.Node, callerOfCenter bool) {
		id := peer.FilePath + ":" + peer.Name
		if !seen[id] {
			seen[id] = true
			nodes = append(nodes, newNode(id, peer.Name, peer.Type, symbolWeight(peer), false))
		}
		if callerOfCenter {
			edges = append(edges, newEdge(id, centerID, 1, false, ""))
		} else {
			edges = append(edges, newEdge(centerID, id, 1, false, ""))
		}
	}

	// Callers matches by bare name only, same caveat ImpactAnalysis/`query
	// callers` already carry -- ambiguous names aren't marked Approximate
	// here (the aggregated dir/file views' edges carry an "approximate"
	// attribute for exactly this, see the Attr* constants in graph.go; a
	// single-function neighborhood is small enough that Locations-style
	// ambiguity is better surfaced by the caller, e.g. in a UI tooltip, than
	// papered over per edge here).
	for _, callerName := range db.callerNames(name) {
		if n := db.findNode(callerName); n != nil {
			addNeighbor(n, true)
		}
	}
	for _, e := range db.edges {
		if e.Type != "calls" || e.Source != name {
			continue
		}
		if n := db.findNode(e.Target); n != nil {
			addNeighbor(n, false)
		}
		// A callee this project hasn't indexed (stdlib/3rd-party, or a
		// same-named-but-different call our name-only match can't place)
		// is silently skipped rather than shown as a dangling, file-less
		// node -- consistent with the dir/file levels dropping External
		// edges outright.
	}

	// nodes[0] is always the center; only its neighbors need a stable order.
	neighbors := nodes[1:]
	sort.Slice(neighbors, func(i, j int) bool { return neighbors[i].ID < neighbors[j].ID })
	return gwmodel.Graph{
		Attributes: map[string]string{model.AttrRoot: centerID, model.AttrLevel: "symbol"},
		Nodes:      nodes,
		Edges:      edges,
	}, nil
}
