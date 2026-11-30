package db

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	gwmodel "github.com/siherrmann/graphWriter/model"
)

// graphBoundary finds every "calls" edge crossing root's own boundary --
// something inside root's subtree calling something entirely outside it,
// or vice versa -- and turns each into an extra External node/edge pair.
// Without this, opening one part of a project on its own (root != ".")
// showed its own children calling each other but nothing about what calls
// into or out of it: querying `platform` alone showed cpu/cuda/metal/mock/
// rocm calling each other, with `engine` -- which very much calls into
// several of them -- simply absent. The relationship was already in the
// data (graphEdges sees it fine from root "."); it just had nowhere to go
// once the scope narrowed to one of root's own children never being
// `engine`. root == "." has nothing outside itself, so this is a no-op there.
//
// The outside end of a boundary edge is attributed to its own top-level
// directory under the *overall* project root, not root's own children --
// and given that same bare path as its ID, identical to what a "dir"-level
// GraphScope rooted at "." would call it, so clicking it (see graph.js)
// opens it as an ordinary scope with no special-casing needed anywhere
// else.
func (db *DB) graphBoundary(ctx context.Context, root, level string, childSet map[string]bool, insideOwner func(string) string) ([]gwmodel.Node, []gwmodel.Edge) {
	if root == "." {
		return nil, nil
	}

	inSubtree := func(path string) bool {
		if path == "" {
			return false
		}
		rel, err := filepath.Rel(root, path)
		return err == nil && !strings.HasPrefix(rel, "..")
	}
	outsideOwner := func(path string) string { return graphOwner(".", "dir", path) }

	// boundaryPair returns the (src, dst) GraphNode IDs a call from
	// srcFile to dstFile represents at this scope's boundary, or ok=false
	// when it isn't a boundary edge at all -- both ends inside (that's
	// graphEdges' own job) or both outside (nothing to do with this scope).
	boundaryPair := func(srcFile, dstFile string) (src, dst string, ok bool) {
		srcIn, dstIn := inSubtree(srcFile), inSubtree(dstFile)
		switch {
		case srcIn && !dstIn:
			return insideOwner(srcFile), outsideOwner(dstFile), true
		case !srcIn && dstIn:
			return outsideOwner(srcFile), insideOwner(dstFile), true
		default:
			return "", "", false
		}
	}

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
		if srcFile == "" {
			continue
		}
		resolved := db.callTarget(ctx, e, srcFile)
		if resolved.External {
			continue
		}

		switch {
		case resolved.TargetFile != "":
			if src, dst, ok := boundaryPair(srcFile, resolved.TargetFile); ok {
				add(src, dst, false, "")
			}
		case resolved.TargetDir != "":
			// A resolved directory without a pinned file still crosses
			// the boundary the same way a file would -- inSubtree/
			// outsideOwner work identically on either shape.
			if src, dst, ok := boundaryPair(srcFile, resolved.TargetDir); ok {
				add(src, dst, false, "")
			}
		default:
			// Rule 5: genuinely ambiguous -- one call site, spread across
			// every distinct boundary pair it could plausibly mean, deduped
			// per pair so one call can't look like N (the same fan-out fix
			// graphEdges itself needed -- see its own doc comment).
			seen := make(map[key]bool)
			for _, n := range db.nodesNamed(e.Target) {
				src, dst, ok := boundaryPair(srcFile, n.FilePath)
				if !ok || seen[key{src, dst}] {
					continue
				}
				seen[key{src, dst}] = true
				add(src, dst, true, resolved.Interface)
			}
		}
	}

	extNames := make(map[string]bool)
	for k := range weight {
		if !childSet[k.src] {
			extNames[k.src] = true
		}
		if !childSet[k.dst] {
			extNames[k.dst] = true
		}
	}
	nodes := make([]gwmodel.Node, 0, len(extNames))
	for name := range extNames {
		nodes = append(nodes, newNode(name, filepath.Base(name), level, 0, true))
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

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

	return nodes, edges
}
