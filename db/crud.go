package db

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// CreateFile creates the file f.Path with f.Content in the project store and
// incrementally updates the Graph DB. A file that is already there is not
// touched unless f.Force says so: the answer is an *ExistsError. With f.Force
// what was in it is recorded in the history as the "before" of an update, so
// reverting the change brings it back.
func (db *DB) CreateFile(ctx context.Context, f *model.File) error {
	path, content := f.Path, f.Content
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	var old []byte
	replaced := false
	switch e, err := db.Layout.Store.Stat(ctx, path); {
	case err == nil && e.Dir:
		return fmt.Errorf("%s is a folder, not a file", path)
	case err == nil && !f.Force:
		return &ExistsError{Path: path}
	case err == nil:
		replaced = true
		if old, err = db.Layout.Store.Read(ctx, path); err != nil {
			return fmt.Errorf("failed to read %s before replacing it: %w", path, err)
		}
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	if err := db.Layout.Store.Write(ctx, path, []byte(content)); err != nil {
		return err
	}

	if db.History != nil {
		var err error
		if replaced {
			_, err = db.History.record(ctx, model.OpUpdate, path, "", string(old), content, "create (replaced the existing file)")
		} else {
			_, err = db.History.record(ctx, model.OpCreate, path, "", "", content, "create")
		}
		if err != nil {
			return err
		}
	}

	// Parse the new file and add to DB
	return db.parseFile(ctx, path)
}

// CreateFolder scaffolds an empty directory (mkdir -p equivalent). Not
// recorded in History: an empty directory has no content to snapshot, and
// creating it is trivially repeatable, unlike losing file content.
func (db *DB) CreateFolder(ctx context.Context, path string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	if err := db.Layout.Store.MkdirAll(ctx, path); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", path, err)
	}
	return nil
}

// CopyFile copies the file src to dst, parses dst into the graph, and records
// the copy as an model.OpCreate in History. A folder is refused with the command
// that copies one. Both src and dst are blacklist-checked:
// dst because it's a write target like any other, and src because copying
// reads its full content -- skipping that check would let a blacklisted
// file's content leak out under a new, non-blacklisted path.
func (db *DB) CopyFile(ctx context.Context, src, dst string, opts model.CopyOptions) error {
	if err := cleanPath(&src); err != nil {
		return err
	}
	if err := cleanPath(&dst); err != nil {
		return err
	}
	if _, err := db.requireKind(ctx, "copy", src, dst, kindName(false)); err != nil {
		return err
	}
	if err := db.Blacklist.Check(src); err != nil {
		return fmt.Errorf("refusing to copy from blacklisted source: %w", err)
	}
	if err := db.Blacklist.Check(dst); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, dst, "copy to"); err != nil {
		return err
	}
	var old []byte
	replaced := false
	if dstInfo, err := db.Layout.Store.Stat(ctx, dst); err == nil {
		if dstInfo.Dir {
			return fmt.Errorf("destination %s is a folder, not a file", dst)
		}
		if src == dst {
			return fmt.Errorf("source and destination are the same file: %s", src)
		}
		if !opts.Force {
			return &ExistsError{Path: dst}
		}
		replaced = true
		if old, err = db.Layout.Store.Read(ctx, dst); err != nil {
			return fmt.Errorf("failed to read %s before replacing it: %w", dst, err)
		}
	}

	content, err := db.Layout.Store.Read(ctx, src)
	if err != nil {
		return fmt.Errorf("failed to read source %s: %w", src, err)
	}
	if err := db.Layout.Store.Write(ctx, dst, content); err != nil {
		return fmt.Errorf("failed to write %s: %w", dst, err)
	}

	if db.History != nil {
		var err error
		if replaced {
			_, err = db.History.record(ctx, model.OpUpdate, dst, "", string(old), string(content), fmt.Sprintf("copy of %s (replaced the existing file)", src))
		} else {
			_, err = db.History.record(ctx, model.OpCreate, dst, "", "", string(content), fmt.Sprintf("copy of %s", src))
		}
		if err != nil {
			return err
		}
	}

	return db.parseFile(ctx, dst)
}

// CopyFolder recursively copies the folder src's contents to dst, parsing
// each copy into the graph. A file is refused with the command that copies
// one.
func (db *DB) CopyFolder(ctx context.Context, src, dst string, opts model.CopyOptions) error {
	if err := cleanPath(&src); err != nil {
		return err
	}
	if err := cleanPath(&dst); err != nil {
		return err
	}
	if _, err := db.requireKind(ctx, "copy", src, dst, kindName(true)); err != nil {
		return err
	}
	if pathInside(src, dst) {
		return fmt.Errorf("cannot copy %s into itself (%s)", src, dst)
	}
	if blocked, err := db.checkTreeBlacklist(ctx, src); err != nil {
		return err
	} else if blocked != "" {
		return fmt.Errorf("refusing to copy %s: contains blacklisted path %s -- ask the user to make this change directly", src, blocked)
	}
	// Everything that would be overwritten is found before the first file is copied: a copy that
	// stops at the first existing file would leave half of the folder behind.
	if !opts.Force {
		found, err := db.conflicts(ctx, src, dst)
		if err != nil {
			return err
		}
		if len(found) > 0 {
			e := &ExistsError{Path: dst, Files: found}
			if len(found) > maxListedConflicts {
				e.Files, e.More = found[:maxListedConflicts], len(found)-maxListedConflicts
			}
			return e
		}
	}

	entries, err := db.Layout.Store.List(ctx, src, true)
	if err != nil {
		return fmt.Errorf("failed to list %s: %w", src, err)
	}
	if err := db.Layout.Store.MkdirAll(ctx, dst); err != nil {
		return fmt.Errorf("failed to create %s: %w", dst, err)
	}
	for _, e := range entries {
		target := path.Join(dst, strings.TrimPrefix(e.Path, src+"/"))
		if e.Dir {
			err = db.Layout.Store.MkdirAll(ctx, target)
		} else {
			err = db.CopyFile(ctx, e.Path, target, opts)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// UpdateLine physically replaces specific lines in a file, then incrementally
// updates the DB. DeleteFunction, UpdateFunction and their type twins delegate here too,
// so the blacklist check and the history recording here cover all three.
func (db *DB) UpdateLine(ctx context.Context, path string, startLine, endLine int, newText string) error {
	return db.updateLines(ctx, path, startLine, endLine, newText, fmt.Sprintf("update line %d-%d", startLine, endLine))
}

// updateLines is UpdateLine with the note the history records for it.
func (db *DB) updateLines(ctx context.Context, path string, startLine, endLine int, newText, note string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	content, err := db.Layout.Store.Read(ctx, path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}
	oldContent := string(content)

	lines := strings.Split(oldContent, "\n")
	if startLine < 1 || startLine > len(lines) {
		return fmt.Errorf("startLine %d out of bounds", startLine)
	}
	if endLine < startLine || endLine > len(lines) {
		return fmt.Errorf("endLine %d out of bounds", endLine)
	}

	// Replace lines (1-indexed)
	var newLines []string
	newLines = append(newLines, lines[:startLine-1]...)

	// An empty newText deletes the lines. A trailing newline ends the last
	// new line (an editor's or a heredoc's text has one) and adds no empty
	// line of its own.
	if newText != "" {
		newLines = append(newLines, strings.Split(strings.TrimSuffix(newText, "\n"), "\n")...)
	}

	newLines = append(newLines, lines[endLine:]...)

	newContent := strings.Join(newLines, "\n")
	if err := db.Layout.Store.Write(ctx, path, []byte(newContent)); err != nil {
		return err
	}

	if db.History != nil {
		if _, err := db.History.record(ctx, model.OpUpdate, path, "", oldContent, newContent, note); err != nil {
			return err
		}
	}

	// Incremental Graph Update:
	db.cleaner.PurgeFile(db, path)

	// Parse the updated file
	return db.parseFile(ctx, path)
}

// insertAfterLine physically inserts text as new lines immediately after
// afterLine (0 inserts at the very top of the file), then incrementally
// updates the DB. It's UpdateLine' insertion-only counterpart -- same
// choke point (blacklist check, atomic write, History recording, re-parse),
// but for adding lines without replacing any, which UpdateLine' [startLine,
// endLine] range can't express on its own. moveDeclaration is its main caller.
func (db *DB) insertAfterLine(ctx context.Context, path string, afterLine int, text string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	content, err := db.Layout.Store.Read(ctx, path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}
	oldContent := string(content)

	lines := strings.Split(oldContent, "\n")
	if afterLine < 0 || afterLine > len(lines) {
		return fmt.Errorf("afterLine %d out of bounds for %s (0-%d)", afterLine, path, len(lines))
	}

	var newLines []string
	newLines = append(newLines, lines[:afterLine]...)
	newLines = append(newLines, strings.Split(text, "\n")...)
	newLines = append(newLines, lines[afterLine:]...)

	newContent := strings.Join(newLines, "\n")
	if err := db.Layout.Store.Write(ctx, path, []byte(newContent)); err != nil {
		return err
	}

	if db.History != nil {
		note := fmt.Sprintf("insert after line %d", afterLine)
		if _, err := db.History.record(ctx, model.OpUpdate, path, "", oldContent, newContent, note); err != nil {
			return err
		}
	}

	// Incremental Graph Update:
	db.cleaner.PurgeFile(db, path)

	// Parse the updated file
	return db.parseFile(ctx, path)
}

// cleanVarIndex drops the variable varName of scopeName in filePath from
// VarIndex.
func (db *DB) cleanVarIndex(varName, filePath, scopeName string) {
	vars := db.varIndex[varName]
	var newVars []*model.Node
	for _, v := range vars {
		if v.FilePath == filePath && v.Scope == scopeName {
			continue // drop it
		}
		newVars = append(newVars, v)
	}
	if len(newVars) == 0 {
		delete(db.varIndex, varName)
		if db.index != nil {
			delete(db.index.VarOffsets, varName)
		}
	} else {
		db.varIndex[varName] = newVars
	}
}

// DeleteFile deletes a file of the project store and instantly removes its Graph Nodes.
func (db *DB) DeleteFile(ctx context.Context, path string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}

	var oldContent string
	if content, readErr := db.Layout.Store.Read(ctx, path); readErr == nil {
		oldContent = string(content)
	}

	if e, err := db.Layout.Store.Stat(ctx, path); err == nil && e.Dir {
		return fmt.Errorf("%s is a folder -- use: delete folder %s", path, path)
	}
	if err := db.Layout.Store.Delete(ctx, path); err != nil {
		return fmt.Errorf("failed to delete file %s: %w", path, err)
	}

	if db.History != nil {
		if _, err := db.History.record(ctx, model.OpDelete, path, "", oldContent, "", "delete"); err != nil {
			return err
		}
	}

	// Clean up graph
	db.cleaner.PurgeFile(db, path)
	db.dropDescriptors(ctx, path)
	return nil
}

// findNode instantly looks up a node by name, lazily loading it from mmap
// if needed. A name can resolve to more than one node (see nodesNamed);
// this returns an arbitrary one of them, for the handful of low-stakes
// callers (e.g. a caller's own display info in ImpactAnalysis/`query
// callers`) where "some node with this name" is good enough. Anything that
// acts on "the" node a name refers to should go through resolveNode
// instead, which refuses rather than guesses when that's not safe.
func (db *DB) findNode(name string) *model.Node {
	nodes := db.nodesNamed(name)
	if len(nodes) == 0 {
		return nil
	}
	return nodes[0]
}

// nodesNamed returns every node named name, lazily hydrating from
// the on-disk index if not already cached in memory. db.Nodes (and the
// on-disk Index.NodeOffsets it's saved from) holds every node with a given
// name, not just one -- see DB.Nodes's doc comment -- so, unlike a plain
// map lookup keyed by bare name elsewhere might suggest, this reliably
// finds every occurrence even when two files declare the same name (e.g.
// the same function name in two sibling packages).
//
// This is how resolveNode tells "the name resolved to *a* node" apart from
// "the name is actually unambiguous" before doing something destructive
// with it.
func (db *DB) nodesNamed(name string) []*model.Node {
	if nodes, ok := db.nodes[name]; ok {
		return nodes
	}
	if db.index != nil {
		if offsets, ok := db.index.NodeOffsets[name]; ok {
			nodes := make([]*model.Node, 0, len(offsets))
			for _, off := range offsets {
				if node, err := db.decodeNodeFromMmap(off); err == nil {
					nodes = append(nodes, node)
				}
			}
			db.nodes[name] = nodes // cache
			return nodes
		}
	}
	return nil
}

// ListName returns every distinct name the graph holds, sorted.
//
// It exists for programs building a value set out of the index -- the symbols
// a constrained decoder may emit, or the subjects of generated requests --
// rather than for anyone to read. Every other lookup here answers a question
// about one name; this answers "which names are there".
//
// With no kind it reads the index's keys directly and decodes nothing: the
// thinIndex is already a map from name to offsets, so the names are free and
// the several thousand nodes behind them are never touched. Filtering by kind
// needs each node's Type and so pays for a full hydration, which is the right
// place to spend it -- a caller that wants only types is asking a question the
// index alone cannot answer.
func (db *DB) ListName(ctx context.Context, kind string) []string {
	kind = strings.TrimSpace(strings.ToLower(kind))
	if kind == "file" {
		return db.filePaths(ctx)
	}
	if kind == "dir" {
		dirs := map[string]bool{}
		for _, file := range db.describableFiles(ctx) {
			addAncestorDirs(dirs, file)
		}
		out := make([]string, 0, len(dirs))
		for dir := range dirs {
			out = append(out, dir)
		}
		sort.Strings(out)
		return out
	}
	if kind == "" {
		return db.allNames()
	}
	seen := make(map[string]struct{})
	db.hydrateAllNodes()

	// "indexed" asks for the paths the GRAPH covers -- the files that have a
	// grammar and were parsed. Narrower than "file" below, and a different
	// question: this is "what can I ask structural questions about".
	if kind == "indexed" {
		for _, nodes := range db.nodes {
			for _, node := range nodes {
				if node.FilePath != "" {
					seen[node.FilePath] = struct{}{}
				}
			}
		}
		for _, vars := range db.varIndex {
			for _, v := range vars {
				if v.FilePath != "" {
					seen[v.FilePath] = struct{}{}
				}
			}
		}
		return sortedNames(seen)
	}

	for name, nodes := range db.nodes {
		if name == "" {
			continue
		}
		for _, node := range nodes {
			if strings.EqualFold(node.Type, kind) {
				seen[name] = struct{}{}
				break
			}
		}
	}
	if kind == "variable" {
		for name := range db.varIndex {
			if name != "" {
				seen[name] = struct{}{}
			}
		}
	}
	return sortedNames(seen)
}

// allNames is every distinct name of the graph, sorted, read from the
// index's keys and the active caches without decoding a node.
func (db *DB) allNames() []string {
	seen := make(map[string]struct{})
	if db.index != nil {
		for name := range db.index.NodeOffsets {
			if name != "" {
				seen[name] = struct{}{}
			}
		}
		for name := range db.index.VarOffsets {
			if name != "" {
				seen[name] = struct{}{}
			}
		}
	}
	// A freshly parsed database has no mmap index behind it yet, so the
	// active caches are the only source -- see the DB doc comment.
	for name := range db.nodes {
		if name != "" {
			seen[name] = struct{}{}
		}
	}
	for name := range db.varIndex {
		if name != "" {
			seen[name] = struct{}{}
		}
	}
	return sortedNames(seen)
}

// filePaths walks the project store and returns every file's store path,
// sorted, honouring the folder list and .gitignore the way indexing does.
//
// It is deliberately the filesystem rather than the graph. The index only
// holds files a grammar could parse, so asking it "which files exist" answers
// a much narrower question than it appears to -- a README, a Makefile, a
// go.mod and every other unparsed file is simply absent. A caller
// constraining an argument on that answer would refuse to read the very
// files a human would reach for first.
func (db *DB) filePaths(ctx context.Context) []string {
	st := db.Layout.Store
	entries, err := st.List(ctx, "", true)
	if err != nil {
		return nil
	}
	files := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.Dir {
			files[e.Path] = true
		}
	}
	var gitignore *Gitignore
	if db.UseGitignore {
		g := &Gitignore{}
		g.addListed(ctx, st, "", "", files)
		if !g.Empty() {
			gitignore = g
		}
	}

	skipped := map[string]bool{}
	out := []string{}
	for _, e := range entries {
		if underSkipped(skipped, "", e.Path) {
			continue
		}
		if e.Dir {
			if db.Ignore.Skip(e.Name()) || (gitignore != nil && gitignore.Match(e.Path, true)) {
				skipped[e.Path] = true
			} else if gitignore != nil {
				gitignore.addListed(ctx, st, e.Path, e.Path, files)
			}
			continue
		}
		if gitignore != nil && gitignore.Match(e.Path, false) {
			continue
		}
		out = append(out, e.Path)
	}
	return out
}

// sortedNames returns the keys of seen, sorted.
func sortedNames(seen map[string]struct{}) []string {
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Locations returns the sorted, deduplicated file paths that define a
// node named name -- the read-only, display-friendly face of
// nodesNamed, used by query commands to warn "this name isn't
// unique" without refusing outright the way a mutation does.
func (db *DB) Locations(name string) []string {
	return distinctFilePaths(db.nodesNamed(name))
}

// resolveNode looks up the node ref names: a bare name ("Helper", or
// "Type.method" for a method), or "path:Name" (also "path:Type.method") to
// pick one of several. Every command that acts on "the" node named something
// (get, update, delete and move of a function or type) goes through this
// single choke point, so they are all disambiguated the same way: a name
// that more than one declaration has is a *model.AmbiguousError listing the
// refs that name each, one that none has wraps model.ErrNotFound.
//
// The index reads names through the name index, so a file must be indexed
// for its declarations to resolve.
func (db *DB) resolveNode(ref string) (*model.Node, error) {
	file, name := "", ref
	if idx := strings.LastIndex(ref, ":"); idx != -1 {
		file, name = storePath(ref[:idx]), ref[idx+1:]
	}
	nodes := db.nodesNamed(name)
	if len(nodes) == 0 {
		nodes = db.methodsNamed(name)
	}
	if file != "" {
		nodes = slices.DeleteFunc(slices.Clone(nodes), func(n *model.Node) bool { return n.FilePath != file })
	}
	switch {
	case len(nodes) == 0 && file != "":
		return nil, fmt.Errorf("%s: %w in %s", name, model.ErrNotFound, file)
	case len(nodes) == 0:
		return nil, fmt.Errorf("%s: %w", name, model.ErrNotFound)
	}
	if refs := nodeRefs(nodes); len(refs) > 1 {
		return nil, &model.AmbiguousError{Name: ref, Locations: refs}
	}
	return nodes[0], nil
}

// nodeRefs are the distinct refs that name each of nodes, sorted: path:Name,
// or path:Type.method where one file holds several nodes of the name. Nodes
// that share one ref (the overloads of one method) cannot be told apart by a
// ref and count once.
func nodeRefs(nodes []*model.Node) []string {
	perFile := map[string]int{}
	for _, n := range nodes {
		perFile[n.FilePath]++
	}
	seen := map[string]bool{}
	var refs []string
	for _, n := range nodes {
		name := n.Name
		if scope := strings.TrimPrefix(n.Scope, "*"); perFile[n.FilePath] > 1 && scope != "" {
			name = scope + "." + n.Name
		}
		if ref := n.FilePath + ":" + name; !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	return refs
}

// distinctFilePaths returns the unique, sorted set of FilePaths across
// nodes.
func distinctFilePaths(nodes []*model.Node) []string {
	seen := make(map[string]bool)
	var paths []string
	for _, n := range nodes {
		if !seen[n.FilePath] {
			seen[n.FilePath] = true
			paths = append(paths, n.FilePath)
		}
	}
	sort.Strings(paths)
	return paths
}

// ListVariable finds variables by name, optionally filtered by scope (function name).
func (db *DB) ListVariable(name string, scope string) []*model.Node {
	var vars []*model.Node

	// Check if already fully in cache
	if cached, ok := db.varIndex[name]; ok {
		vars = cached
	} else if db.index != nil {
		if offsets, ok := db.index.VarOffsets[name]; ok {
			for _, offset := range offsets {
				node, err := db.decodeNodeFromMmap(offset)
				if err == nil {
					vars = append(vars, node)
				}
			}
			db.varIndex[name] = vars // Cache it
		}
	}

	if scope == "" {
		return vars
	}

	var filtered []*model.Node
	for _, v := range vars {
		if v.Scope == scope {
			filtered = append(filtered, v)
		}
	}
	return filtered
}

// methodsOf returns all function nodes attached to a specific struct
// (Scope). Since db.Nodes holds every node with a given name rather than
// collapsing same-named ones (see its doc comment), two different structs
// (in different files) that happen to share a method name no longer cost
// each other their copy of it the way a single-value map would.
//
// It still can't fully attribute methods when structName *itself* is
// defined in more than one file (two same-named structs): Scope is a bare
// string, not file-qualified, so this returns every matching method from
// every one of them. Callers that need to tell those apart should check
// Locations(structName) first and warn/refuse the way resolveNode does
// for a single node.
func (db *DB) methodsOf(structName string) []*model.Node {
	db.hydrateAllNodes()
	var methods []*model.Node
	for _, nodes := range db.nodes {
		for _, node := range nodes {
			if node.Type == "func" && node.Scope == structName {
				methods = append(methods, node)
			}
		}
	}
	// db.Nodes is a map, so iteration order is random -- sort for a stable,
	// sensible result instead of shuffling on every call.
	sort.Slice(methods, func(i, j int) bool {
		if methods[i].FilePath != methods[j].FilePath {
			return methods[i].FilePath < methods[j].FilePath
		}
		return methods[i].Line < methods[j].Line
	})
	return methods
}

// ListMethod lists the methods attached to the type typeName, by file and line.
func (db *DB) ListMethod(typeName string) *model.MethodList {
	return &model.MethodList{Type: typeName, Methods: db.methodsOf(typeName), Locations: db.Locations(typeName)}
}

// GetImplementation checks interface fulfillment by method name, the way Go does it
// structurally, for every language whose grammar declares an Interface rule.
// With typeName "" it lists every type that fulfills iface; with a type it
// lists what that type is missing. An iface that names no interface is an
// error.
func (db *DB) GetImplementation(iface, typeName string) (*model.Implementation, error) {
	methods, found := db.interfaceMethods(iface)
	if !found {
		return nil, fmt.Errorf("%s is not a known interface -- get type %s shows what it actually is", iface, iface)
	}
	out := &model.Implementation{Interface: iface, Type: typeName, Methods: methods, Locations: db.Locations(iface)}
	if typeName == "" {
		out.Types, _ = db.typesImplementing(iface)
	} else {
		out.Missing, _ = db.implements(typeName, iface)
	}
	return out, nil
}

// interfaceMethods returns the method names interfaceName's grammar rule
// declared for it -- populated into an Interface-typed node's Metadata
// while parsing (see parser.parseBlockEdges's InterfaceMethod handling,
// and go.grammar/ts.grammar/java.grammar's own InterfaceMethod rules) --
// and whether interfaceName names an interface node at all. If the same
// name resolves to more than one interface (two same-named interfaces in
// different files), this uses whichever nodesNamed happens to
// return first -- callers that care should check Locations the way
// methodsOf's own callers already do.
func (db *DB) interfaceMethods(interfaceName string) ([]string, bool) {
	for _, n := range db.nodesNamed(interfaceName) {
		if n.Type == "interface" {
			if m := n.Metadata["InterfaceMethods"]; m != "" {
				return strings.Split(m, ","), true
			}
			return nil, true
		}
	}
	return nil, false
}

// implements reports whether typeName's own methods (methodsOf) cover
// every method interfaceName declares -- by name only, not full
// signature, the same lexical/approximate tradeoff this graph already
// makes elsewhere (see parseBlockEdges's InnerCall handling for why: a
// resolver with no real type-checker behind it can tell "has a method
// called Write" from source alone, not "has a method called Write whose
// signature matches exactly"). missing lists interfaceName's methods
// typeName does not have (empty and ok if it fulfills it); ok is false
// if interfaceName names no interface node at all.
func (db *DB) implements(typeName, interfaceName string) (missing []string, ok bool) {
	methods, found := db.interfaceMethods(interfaceName)
	if !found {
		return nil, false
	}
	have := make(map[string]bool)
	for _, m := range db.methodsOf(typeName) {
		have[m.Name] = true
	}
	for _, m := range methods {
		if !have[m] {
			missing = append(missing, m)
		}
	}
	return missing, true
}

// typesImplementing returns, sorted, every "type" node's name that
// fulfills interfaceName (see Implements) -- ok is false if
// interfaceName names no interface node at all.
func (db *DB) typesImplementing(interfaceName string) (names []string, ok bool) {
	if _, found := db.interfaceMethods(interfaceName); !found {
		return nil, false
	}
	db.hydrateAllNodes()
	seen := make(map[string]bool)
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if n.Type != "type" || seen[n.Name] {
				continue
			}
			if missing, _ := db.implements(n.Name, interfaceName); len(missing) == 0 {
				seen[n.Name] = true
				names = append(names, n.Name)
			}
		}
	}
	sort.Strings(names)
	return names, true
}

// DeleteFolder recursively deletes a folder of the project store and removes all associated Graph Nodes.
// Unlike Replace, this refuses the whole operation (rather than skipping
// individual files) if any contained file is blacklisted -- a partially
// deleted directory is a worse outcome than an upfront refusal.
func (db *DB) DeleteFolder(ctx context.Context, dirPath string) error {
	if err := cleanPath(&dirPath); err != nil {
		return err
	}
	if blocked, err := db.checkTreeBlacklist(ctx, dirPath); err != nil {
		return err
	} else if blocked != "" {
		return fmt.Errorf("refusing to delete %s: contains blacklisted path %s -- ask the user to make this change directly", dirPath, blocked)
	}
	if err := db.sealTree(ctx, dirPath, "delete"); err != nil {
		return err
	}

	// Snapshot every regular file's content before anything is removed, so
	// each one can be recorded (and later reverted) individually.
	var removedFiles []string
	var removedContent []string
	if db.History != nil {
		// A file that cannot be read cannot be recorded, so nothing is removed.
		entries, err := db.Layout.Store.List(ctx, dirPath, true)
		if err != nil {
			return fmt.Errorf("failed to snapshot %s before deleting it: %w", dirPath, err)
		}
		for _, e := range entries {
			if e.Dir {
				continue
			}
			content, err := db.Layout.Store.Read(ctx, e.Path)
			if err != nil {
				return fmt.Errorf("failed to snapshot %s before deleting it: %w", dirPath, err)
			}
			removedFiles = append(removedFiles, e.Path)
			removedContent = append(removedContent, string(content))
		}
	}

	db.cleaner.PurgeTree(db, dirPath)

	if err := db.Layout.Store.Delete(ctx, dirPath); err != nil {
		return fmt.Errorf("failed to delete directory %s: %w", dirPath, err)
	}
	db.dropDescriptors(ctx, dirPath)

	if db.History != nil {
		for i, path := range removedFiles {
			if _, err := db.History.record(ctx, model.OpDelete, path, "", removedContent[i], "", "delete directory "+dirPath); err != nil {
				return err
			}
		}
	}
	return nil
}

// nodeLineRange returns the [startLine, endLine] (1-indexed, inclusive)
// that a node's full source spans, including its doc comment if it has
// one -- the range every node-boundary operation (Source,
// DeleteFunction, UpdateFunction, MoveFunction) needs and previously each recomputed
// on its own.
func nodeLineRange(node *model.Node) (startLine, endLine int) {
	startLine = node.Line
	if node.CommentStartLine > 0 && node.CommentStartLine < startLine {
		startLine = node.CommentStartLine
	}
	endLine = node.EndLine
	if endLine < startLine {
		endLine = startLine
	}
	return startLine, endLine
}

// Source reads node's file and extracts the text nodeLineRange
// describes -- Source's implementation, exported so a caller that
// already has a resolved *model.Node (e.g. from resolveNode, as MoveFunction does) can
// reuse it without resolving the same ref a
// second time.
func (db *DB) Source(ctx context.Context, node *model.Node) (string, error) {
	content, err := db.Layout.Store.Read(ctx, node.FilePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file %s: %w", node.FilePath, err)
	}

	lines := strings.Split(string(content), "\n")
	startLine, endLine := nodeLineRange(node)

	if startLine < 1 || endLine > len(lines) {
		return "", fmt.Errorf("node line boundaries out of bounds for file %s", node.FilePath)
	}

	return strings.Join(lines[startLine-1:endLine], "\n"), nil
}

// UpdateFile replaces an existing file's whole content with content, exactly as
// given, and brings the graph up to date.
//
// It is the edit a person makes by typing into an editor, as opposed to the
// line- and node-shaped edits an agent makes: the same choke point (blacklist
// check, atomic write, History record, re-parse), but the bytes are written
// as they came. UpdateLine, CreateFile and friends run Go source through the
// formatter; here that would change what somebody just typed under them, so it
// does not. The file must exist -- creating one is CreateFile's job.
//
// With f.Seal set it changes the file's seal instead of its content, and
// f.Content must be empty: a sealed file is refused by every mutation until an
// explicit model.SealOpen lifts the seal.
func (db *DB) UpdateFile(ctx context.Context, f *model.File) error {
	path, content := f.Path, f.Content
	if f.Seal != "" {
		if content != "" {
			return fmt.Errorf("give %s new content or a seal, not both", path)
		}
		if err := cleanPath(&path); err != nil {
			return err
		}
		if e, err := db.Layout.Store.Stat(ctx, path); err != nil {
			return fmt.Errorf("failed to stat %s: %w", path, err)
		} else if e.Dir {
			return fmt.Errorf("%s is a folder -- use: update folder %s --%s", path, path, sealFlag(f.Seal))
		}
		return db.setSeal(ctx, path, f.Seal)
	}
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	old, err := db.Layout.Store.Read(ctx, path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}
	if string(old) == content {
		return nil
	}
	if err := db.Layout.Store.Write(ctx, path, []byte(content)); err != nil {
		return err
	}
	if db.History != nil {
		if _, err := db.History.record(ctx, model.OpUpdate, path, "", string(old), content, "write file"); err != nil {
			return err
		}
	}

	db.cleaner.PurgeFile(db, path)
	if _, supported := db.engine.Grammars[filepath.Ext(path)]; !supported {
		return nil // a README or a config: nothing in the graph to refresh
	}
	return db.parseFile(ctx, path)
}

// CreateLine adds newText to a file after line number after (0 puts it at the
// top), leaving every other line as it is. It is the add that UpdateLine, which
// only replaces a range, does not have.
func (db *DB) CreateLine(ctx context.Context, path string, after int, newText string) error {
	if newText == "" {
		return fmt.Errorf("nothing to insert: the text is empty")
	}
	if err := cleanPath(&path); err != nil {
		return err
	}
	content, err := db.Layout.Store.Read(ctx, path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}
	lines := strings.Split(string(content), "\n")
	real := len(lines)
	if lines[real-1] == "" {
		real-- // the newline that ends the file is not a line of its own
	}
	if after < 0 || after > real {
		return fmt.Errorf("line %d out of bounds: the file has %d lines, so insert after 0 to %d", after, real, real)
	}

	note := fmt.Sprintf("insert lines after %d", after)
	// As in updateLines, a trailing newline ends the last inserted line.
	body := strings.TrimSuffix(newText, "\n")
	switch {
	case real == 0:
		return db.updateLines(ctx, path, 1, 1, newText, note)
	case after == 0:
		return db.updateLines(ctx, path, 1, 1, body+"\n"+lines[0], note)
	default:
		return db.updateLines(ctx, path, after, after, lines[after-1]+"\n"+body, note)
	}
}

// methodsNamed finds the method that ref names as Type.method (a leading * on
// the receiver does not matter). It returns nothing for a ref that is not of
// that shape.
func (db *DB) methodsNamed(ref string) []*model.Node {
	dot := strings.LastIndex(ref, ".")
	if dot <= 0 || dot == len(ref)-1 {
		return nil
	}
	scope, name := ref[:dot], ref[dot+1:]
	var out []*model.Node
	for _, n := range db.nodesNamed(name) {
		if strings.TrimPrefix(n.Scope, "*") == scope {
			out = append(out, n)
		}
	}
	return out
}
