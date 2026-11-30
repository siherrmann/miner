package db

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/siherrmann/miner/model"
)

// GetTree is the project's whole shape in one graph: root, the folders and
// files below it down to depth levels of folders, and -- when symbols is set
// -- each file's top-level functions and types. Every node carries its
// descriptor as Description and how far to trust it as model.AttrStatus, and
// containment is model.AttrParent.
//
// Graph answers "what talks to what" one level per call. This answers "what
// is where, and what is it for" in one, which is the question a model has to
// hold before deciding where something new belongs. It carries no edges: at
// this size the descriptors are the content, and a caller that wants the
// calls asks Graph for the level it is looking at.
//
// depth counts folder levels below root: 0 is root and what sits directly in
// it, 1 also goes one folder down, and so on; negative means no limit.
// Anything planned (a descriptor for a path that is not on disk yet) is
// included where it falls, so a design shows up in the overview before any
// of it is written.
func (db *DB) GetTree(ctx context.Context, root string, depth int, symbols bool) (gwmodel.Graph, error) {
	root = normalizePath(root)
	if root == "" {
		root = "."
	}
	descs, err := db.descs(ctx)
	if err != nil {
		return gwmodel.Graph{}, err
	}

	type entry struct {
		id, kind string
	}
	entries := map[string]entry{}
	relDepth := func(id string) int { // folder levels of id's containing folder below root
		rel := id
		if root != "." {
			rel = strings.TrimPrefix(id, root+"/")
		}
		return strings.Count(rel, "/")
	}
	within := func(id string) bool {
		return root == "." || id == root || strings.HasPrefix(id, root+"/")
	}
	addDir := func(dir string) {
		for ; dir != "." && dir != "" && within(dir); dir = filepath.ToSlash(filepath.Dir(dir)) {
			entries[dir] = entry{dir, model.KindDir}
		}
	}

	addDirWithin := func(dir string) {
		for ; dir != "." && dir != "" && within(dir); dir = filepath.ToSlash(filepath.Dir(dir)) {
			if depth < 0 || relDepth(dir) <= depth {
				entries[dir] = entry{dir, model.KindDir}
			}
		}
	}

	for _, file := range db.filePaths(ctx) {
		file = filepath.ToSlash(file)
		if db.graphNoiseFile(ctx, file) || !within(file) || file == root {
			continue
		}
		// Folders show down to depth on their own account, not only when a
		// file within reach lives in them: one just past the reach of any
		// file is still worth naming, as a folder whose contents are not
		// expanded.
		addDirWithin(filepath.ToSlash(filepath.Dir(file)))
		if depth >= 0 && relDepth(file) > depth {
			continue
		}
		entries[file] = entry{file, model.KindFile}
	}
	if root != "." {
		if info := db.fingerprint(ctx, root); info != "" {
			entries[root] = entry{root, model.KindDir}
		}
	}

	// Planned entries: on disk they would be found above; these are the ones
	// that are not, and their ancestors need a node too or the tree has a
	// child with no parent.
	for _, d := range descs.All() {
		file := strings.SplitN(d.Path, ":", 2)[0]
		if !within(file) || d.Kind == model.KindFunc || d.Kind == model.KindType {
			continue
		}
		if depth >= 0 && relDepth(file) > depth {
			continue
		}
		if _, ok := entries[d.Path]; !ok {
			entries[d.Path] = entry{d.Path, d.Kind}
			addDir(filepath.ToSlash(filepath.Dir(d.Path)))
		}
	}

	weights := map[string]int{}
	db.hydrateAllNodes()
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			file := filepath.ToSlash(n.FilePath)
			for p := file; p != "." && p != ""; p = filepath.ToSlash(filepath.Dir(p)) {
				weights[p]++
			}
			weights["."]++
		}
	}

	if symbols {
		for id, e := range entries {
			if e.kind != model.KindFile {
				continue
			}
			for _, s := range db.ListSymbol(ctx, id) {
				if s.Scope != "" {
					continue
				}
				sid := id + ":" + s.Name
				entries[sid] = entry{sid, s.Type}
			}
		}
		for _, d := range descs.All() {
			if d.Kind != model.KindFunc && d.Kind != model.KindType {
				continue
			}
			file := strings.SplitN(d.Path, ":", 2)[0]
			if !within(file) || (depth >= 0 && relDepth(file) > depth) {
				continue
			}
			if _, ok := entries[file]; !ok {
				entries[file] = entry{file, model.KindFile}
				addDir(filepath.ToSlash(filepath.Dir(file)))
			}
			entries[d.Path] = entry{d.Path, d.Kind}
		}
	}

	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	g := gwmodel.Graph{Attributes: map[string]string{model.AttrRoot: root, model.AttrLevel: "tree"}}
	for _, id := range ids {
		e := entries[id]
		name := filepath.Base(id)
		parent := ""
		if i := strings.LastIndex(id, ":"); i != -1 {
			name, parent = id[i+1:], id[:i]
		} else if id != root && id != "." {
			parent = filepath.ToSlash(filepath.Dir(id))
			if root == "." && parent == "." {
				parent = "."
			}
		}
		if id == root {
			parent = ""
		}
		n := newNode(id, name, e.kind, weights[id], false)
		if parent != "" {
			n.Attributes[model.AttrParent] = parent
		}
		if d, err := db.GetDescriptor(ctx, id); err == nil {
			n.Description = d.Text
			n.Attributes[model.AttrStatus] = d.Status
		} else {
			// Not on disk and nothing planned it directly: it is here only
			// because something planned inside it, so it is planned too.
			n.Attributes[model.AttrStatus] = model.StatusPlanned
		}
		g.Nodes = append(g.Nodes, n)
	}
	if root == "." {
		// The project itself, so the overview has a top to hang everything on
		// and a place for "what is this project".
		n := newNode(".", ".", model.KindDir, weights["."], false)
		if d, err := db.GetDescriptor(ctx, "."); err == nil {
			n.Description = d.Text
			n.Attributes[model.AttrStatus] = d.Status
		}
		g.Nodes = append([]gwmodel.Node{n}, g.Nodes...)
	}
	return g, nil
}
