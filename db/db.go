// Package db is the symbol index of a project: parsing source files into a
// code graph, querying it, mutating files through it (with history, blacklist
// and seals), and the descriptors that say what each part of the project does.
package db

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/lock"
)

// DB represents the Graph Database holding nodes and edges.
type DB struct {
	engine *parser.Engine

	index   *thinIndex                      // The lightweight lookup index
	indexer *indexer[thinIndex, model.Node] // Generic mmap+gob engine backing index (see indexer.go)

	// Active caches (populated either during fresh parsing or lazy loading).
	// nodes is keyed by bare name but, like varIndex, holds every node with
	// that name rather than just one -- two files can declare the same
	// name (e.g. the same function name in two sibling packages) without
	// one silently overwriting the other's entry. See nodesNamed
	// and resolveNode for how callers pick a specific one when it matters.
	nodes    map[string][]*model.Node
	varIndex map[string][]*model.Node
	edges    []*model.Edge

	// Ignore is the set of directory names Index will not descend
	// into. Nil ignores nothing, so a DB built without thinking about it
	// behaves as it always did; New sets the defaults (see
	// defaultIgnoreDirs), and a caller that wants different ones replaces it
	// before indexing.
	Ignore IgnoreSet

	// UseGitignore honours the repository's own .gitignore during indexing,
	// on top of Ignore.
	//
	// On top of, not instead of, and the reason is in the .gitignore files
	// people actually write: most say nothing about node_modules because git
	// never needed telling twice, and a directory that is not a repository
	// has none at all. What .gitignore adds is the half a directory list
	// cannot reach -- a .env, a credentials file, a local override -- which
	// is a matter of what an agent should be able to find by searching for a
	// key name, not merely of noise.
	UseGitignore bool

	// gitignore is the loaded matcher, built at the start of a walk.
	gitignore *Gitignore

	// Exclude is the file-level glob-pattern exclude set Index
	// checks before -- and merges with -- .minerignore itself (see
	// minerignore.go, Index). Nil excludes nothing, mirroring
	// Ignore's own zero-value contract; New sets the defaults (see
	// defaultTestPatterns via NewExcludeSet), and a caller that wants
	// different ones replaces it before indexing, or extends it with
	// --exclude.
	Exclude *Gitignore

	// UseMinerignore honours the project's own .minerignore during
	// indexing, on top of Exclude -- the same "on top of, not instead of"
	// relationship UseGitignore has with Ignore, and for an analogous
	// reason: Exclude is what every project gets by default (the language
	// test-file conventions), .minerignore is what one particular project
	// additionally wants excluded that isn't tracked-vs-untracked the way
	// .gitignore's own purpose is (a test fixture or generated file can be
	// checked into git and still not belong in the dependency graph).
	UseMinerignore bool

	// minerignore is the loaded matcher, built at the start of a walk by
	// merging Exclude with the project's own .minerignore file (if any) --
	// the file-level analogue of db.gitignore.
	minerignore *Gitignore

	// fileNames and deltaFiles belong to the delta mechanism (delta.go).
	fileNames  map[string]map[string]bool
	deltaFiles map[string]fileDelta

	// imports holds every file's parsed import declarations, keyed by
	// FilePath -- one file's worth of imports is small, so (like edges,
	// unlike Nodes/VarIndex) these are kept fully in memory rather than
	// mmap-backed, and saved/loaded whole with the rest of thinIndex. See
	// resolve.go for what this is actually for: resolving a qualified call
	// back to the file it really came from instead of guessing by name.
	imports map[string][]model.Import

	// goModulePath/goModuleLoaded cache go.mod's module line for the life
	// of this DB (see resolveGoModule in resolve_go.go) -- it can't change
	// mid-run, and every resolved Go import would otherwise re-read and
	// re-parse the same file.
	goModulePath   string
	goModuleLoaded bool

	// goWorkspaceModules/goWorkspaceLoaded cache go.work's member modules
	// (see loadGoWorkspace in resolve_go.go) the same way -- nil/true when
	// there's no go.work at all, which is the common case (a project
	// indexed at one module's own root, not a workspace root).
	goWorkspaceModules map[string]string
	goWorkspaceLoaded  bool

	// cleaner holds the purge/reference/diagnostics housekeeping shared by
	// every mutating method (see cleaner.go). Always non-nil.
	cleaner *cleaner

	// lock is the cross-process lock while Lock holds it (see Lock).
	lock *lock.Lock

	// Layout is where this DB's project and own files live: the project's
	// store, the data folder in it and the local cache (see Layout). Set it
	// with UseLayout; every file access goes through Layout.Store, and every
	// path a method takes or records is a store path (slash separated,
	// relative to the store root, see store.Clean).
	Layout Layout

	// descriptors is what the project says each folder, file and planned
	// symbol is for (see descriptors.go). Loaded on first use.
	descriptors *descriptorStore

	// History is the append-only, revertible change log (see history.go).
	// Left nil, history recording is simply skipped -- like Blacklist, it's
	// an opt-in feature callers enable explicitly (see command.LoadDBForMutation),
	// not a load-bearing default every test needs to wire up.
	History *History

	// Blacklist guards every mutating method against protected paths. Left
	// nil, mutations are unrestricted (see Blacklist.Check) -- callers that
	// want enforcement populate it explicitly, see LoadBlacklist.
	Blacklist *Blacklist

	// Seals refuses changes to sealed folders and files and sets the seals
	// (see seal.go and core/seal). Left nil, nothing is sealed and nothing can
	// be.
	Seals Seals
}

// New initializes a new Graph Database.
func New(customGrammars []string) (*DB, error) {
	eng, err := parser.NewEngine(customGrammars)
	if err != nil {
		return nil, fmt.Errorf("failed to init parser engine: %w", err)
	}

	return &DB{
		engine:         eng,
		nodes:          make(map[string][]*model.Node),
		varIndex:       make(map[string][]*model.Node),
		edges:          make([]*model.Edge, 0),
		imports:        make(map[string][]model.Import),
		Ignore:         NewIgnoreSet(true),
		Exclude:        NewExcludeSet(true),
		UseMinerignore: true,
		UseGitignore:   true,
		cleaner:        &cleaner{},
	}, nil
}

// UseLayout points this DB at layout: its store holds the project and the
// data folder, which is left out of every index walk.
func (db *DB) UseLayout(ctx context.Context, layout Layout) error {
	if err := layout.check(); err != nil {
		return err
	}
	db.Layout = layout
	db.descriptors = nil
	// The data folder is not part of the project it describes: indexing it
	// would put miner's own index into miner's index.
	if db.Ignore != nil {
		db.Ignore[layout.topDir()] = true
	}
	return nil
}

// Lock takes the cross-process lock of this DB's layout (see store/lock), so
// concurrent miner invocations, on one machine or on several sharing one S3
// store, queue up instead of racing on the index and the source files. It
// waits for another holder up to Layout.LockTimeout (DefaultLockTimeout when
// 0), or until ctx ends; a holder that is still there then is lock.ErrBusy. A
// caller that mutates takes it BEFORE LoadIndex: loading first would work
// from the index as it was before the holder's changes.
func (db *DB) Lock(ctx context.Context) error {
	if db.lock != nil {
		return nil
	}
	timeout := db.Layout.LockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	l, err := lock.Acquire(ctx, db.Layout.Store, db.Layout.Lock(), lock.Options{Timeout: timeout})
	if err != nil {
		return err
	}
	db.lock = l
	return nil
}

// Unlock releases the lock Lock took. Safe to call when it was never taken.
func (db *DB) Unlock(ctx context.Context) error {
	if db.lock == nil {
		return nil
	}
	l := db.lock
	db.lock = nil
	return l.Release(ctx)
}

// Close releases whatever LoadIndex mapped into memory (see
// indexer.Close's own doc comment on why this matters for a long-lived
// caller and not for a short-lived CLI invocation). Safe to call on a DB
// that was never LoadIndex'd (nothing to release yet) or has no indexer
// at all.
func (db *DB) Close() error {
	if db.indexer == nil {
		return nil
	}
	return db.indexer.Close()
}

// decodeNodeFromMmap reads the node stored at offset of the base data file.
func (db *DB) decodeNodeFromMmap(offset int64) (*model.Node, error) {
	if db.indexer == nil {
		return nil, fmt.Errorf("mmap data not loaded")
	}
	node, err := db.indexer.Decode(offset)
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// candidateFiles returns every file path known to the DB: the loaded index's
// file list if present (the fast path after LoadIndex), or a scan of the
// in-memory node/variable maps otherwise (a fresh in-process parse that
// hasn't been saved yet). Shared by Search and cleaner.UpdateReferences so
// there's one place that knows how to enumerate "all indexed files".
func (db *DB) candidateFiles(ctx context.Context) []string {
	indexed := db.index != nil && len(db.index.Files) > 0
	if indexed {
		return db.withUnindexedFiles(ctx, db.index.Files)
	}

	uniqueFiles := make(map[string]bool)
	for _, nodes := range db.nodes {
		for _, node := range nodes {
			if node.FilePath != "" {
				uniqueFiles[node.FilePath] = true
			}
		}
	}
	for _, vars := range db.varIndex {
		for _, v := range vars {
			if v.FilePath != "" {
				uniqueFiles[v.FilePath] = true
			}
		}
	}
	var filePaths []string
	for path := range uniqueFiles {
		filePaths = append(filePaths, path)
	}
	return db.withUnindexedFiles(ctx, filePaths)
}

// withUnindexedFiles adds the files of the project that no grammar could parse.
//
// Search has to cover the whole project, not only the part a grammar
// understood. An index holds parsed files, so a search scoped to it cannot
// see a README, an ARCHITECTURE.md, a Makefile or a config -- which is to
// say it cannot see the places a project explains ITSELF. Asked where
// performance is discussed it answers "nowhere", while the design document
// saying so sits unread, and that answer is indistinguishable from the truth.
//
// It also closes a disagreement between two halves of the same tool:
// `get file` reads any file on disk, while the code search (`search --code`) could only find
// parsed ones. A file that can be read but not found is a trap.
//
// Paths are store paths, like the ones passed in.
func (db *DB) withUnindexedFiles(ctx context.Context, known []string) []string {
	// Only where a loaded index says a real project is underneath: an
	// in-memory database built around a handful of files is not one.
	if db.index == nil {
		return known
	}

	seen := make(map[string]struct{}, len(known))
	for _, path := range known {
		seen[path] = struct{}{}
	}

	out := known
	for _, path := range db.filePaths(ctx) {
		if _, already := seen[path]; already {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out
}

// hydrateAllNodes fully loads the graph into the active cache.
// Used for operations that require scanning every single node (like Search, Move).
func (db *DB) hydrateAllNodes() {
	if db.index != nil {
		for name, offsets := range db.index.NodeOffsets {
			if _, ok := db.nodes[name]; !ok {
				var nodes []*model.Node
				for _, off := range offsets {
					if node, err := db.decodeNodeFromMmap(off); err == nil {
						nodes = append(nodes, node)
					}
				}
				db.nodes[name] = nodes
			}
		}
		for name, offsets := range db.index.VarOffsets {
			if _, ok := db.varIndex[name]; !ok {
				var vars []*model.Node
				for _, off := range offsets {
					if node, err := db.decodeNodeFromMmap(off); err == nil {
						vars = append(vars, node)
					}
				}
				db.varIndex[name] = vars
			}
		}
	}
}

// cleanPath turns the caller's *p into a store path of a file or folder
// (not the root), refusing one that leaves the store (store.ErrBadPath). It is
// the one place a path given to a db method is checked.
func cleanPath(p *string) error {
	c, err := store.CleanFile(*p)
	if err != nil {
		return err
	}
	*p = c
	return nil
}

// parseFile reads the file at the store path path and incrementally updates
// the graph; path is also what FilePath records.
func (db *DB) parseFile(ctx context.Context, path string) error {
	content, err := db.Layout.Store.Read(ctx, path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}
	return db.parseContent(path, content)
}

// parseContent parses content as the file storePath into the graph.
func (db *DB) parseContent(storePath string, content []byte) error {
	ext := filepath.Ext(storePath)
	if !db.engine.Supports(ext) {
		// A file type with no grammar (a Makefile, a .templ) is simply not indexed.
		// That is not a failure of whatever wrote it: by the time this runs the
		// write has happened, and an error here reported an applied edit as failed.
		db.cleaner.PurgeFile(db, storePath)
		return nil
	}
	db.engine.TakeProblems() // drop what an earlier file left unclaimed
	nodes, edges, err := db.engine.ParseChunk(string(content), ext)
	if err != nil {
		return fmt.Errorf("failed to parse chunk in %s: %w", storePath, err)
	}

	// Purge storePath own prior nodes/edges/variables (if any) in one pass
	// before adding the fresh batch below, rather than dropping-and-adding
	// per node: two different receivers declaring a same-named method in
	// the same file (a FileWriter.Write and a Logger.Write, say) are both
	// real, distinct nodes in THIS SAME batch, and a per-node drop-any-
	// existing-entry-for-this-file-under-this-name step -- what the now-
	// removed replaceNodeForFile used to do -- would make the second one
	// inserted silently evict the first, since both share a name and a
	// FilePath. PurgeFile only touches storePath name by name, so it
	// correctly leaves an unrelated file own same-named node alone.
	db.cleaner.PurgeFile(db, storePath)

	// Update the graph
	for _, n := range nodes {
		n.FilePath = storePath
		// Bring the name's other nodes into the cache first: a name that is in
		// db.Nodes is never read from the index again, so appending to an
		// unloaded name would hide its other nodes.
		db.nodesNamed(n.Name)
		db.nodes[n.Name] = append(db.nodes[n.Name], n)

		// Populate variable index from children
		for _, child := range n.Children {
			if child.Type == "variable" {
				child.FilePath = storePath
				db.ensureVar(child.Name)
				db.varIndex[child.Name] = append(db.varIndex[child.Name], child)
			}
		}
	}
	db.noteNames(storePath, nodes)
	db.edges = append(db.edges, edges...)

	// Imports are a per-file fact (see DB.Imports), so re-parsing path
	// simply replaces its entry outright -- no merge needed the way Nodes'
	// per-name map requires one. A language with no import grammar yet
	// (ParseImports' style-less default) returns nil here, which correctly
	// clears any stale entry from before this file existed under that name.
	imports, err := db.engine.ParseImports(string(content), ext)
	if err != nil {
		return fmt.Errorf("failed to parse imports in %s: %w", storePath, err)
	}
	db.imports[storePath] = imports
	db.cleaner.diags.add(lexerDiagnostics(storePath, db.engine.TakeProblems())...)
	return nil
}

// Index parses every supported file below the store folder dirPath (""
// or "." for the whole project) into the graph.
func (db *DB) Index(ctx context.Context, dirPath string) error {
	return db.WalkFiles(ctx, dirPath, func(e store.Entry) error {
		if _, supported := db.engine.Grammars[filepath.Ext(e.Path)]; !supported {
			return nil
		}
		return db.parseFile(ctx, e.Path)
	})
}

// WalkFiles calls fn for every file below the store folder dirPath that the
// ignore rules (default directory list, .gitignore, default test patterns,
// .minerignore, generated templ output) let through, in path order. Links are
// never reached: a store does not list them. It is the walk Index is built
// on, shared with the incremental scan so both agree on what belongs to the
// project.
func (db *DB) WalkFiles(ctx context.Context, dirPath string, fn func(e store.Entry) error) error {
	root, err := store.Clean(dirPath)
	if err != nil {
		return err
	}
	entries, err := db.Layout.Store.List(ctx, root, true)
	if err != nil {
		return fmt.Errorf("walking %s: %w", dirPath, err)
	}
	files := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.Dir {
			files[e.Path] = true
		}
	}
	db.loadIgnores(ctx, root, files)

	skipped := map[string]bool{}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if underSkipped(skipped, root, e.Path) {
			continue
		}
		rel := relativeToRoot(root, e.Path)
		if e.Dir {
			if db.skipDir(ctx, e.Path, rel, files) {
				skipped[e.Path] = true
			}
			continue
		}
		if db.gitignore != nil && db.gitignore.Match(rel, false) {
			continue
		}
		// File-level exclusion: the default test-file patterns, --exclude,
		// and the project's own .minerignore (see minerignore.go).
		if db.minerignore != nil && db.minerignore.Match(rel, false) {
			continue
		}
		// Output generated from a .templ file that is itself indexed would declare
		// every component a second time, and nobody edits it by hand.
		if isGeneratedFromTempl(e.Path, files) {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

// loadIgnores builds the matchers of a walk of root: the root's .gitignore,
// and Exclude merged with the root's .minerignore. files are the walk's
// files, so only an ignore file that is there is read.
func (db *DB) loadIgnores(ctx context.Context, root string, files map[string]bool) {
	db.gitignore = nil
	if db.UseGitignore {
		g := &Gitignore{}
		g.addListed(ctx, db.Layout.Store, root, "", files)
		if !g.Empty() {
			db.gitignore = g
		}
	}
	db.minerignore = nil
	merged := &Gitignore{filename: ".minerignore"}
	if db.Exclude != nil {
		merged.rules = append(merged.rules, db.Exclude.rules...)
	}
	if db.UseMinerignore {
		merged.addListed(ctx, db.Layout.Store, root, "", files)
	}
	if !merged.Empty() {
		db.minerignore = merged
	}
}

// skipDir reports whether the walk leaves out the folder dir (rel to the
// walk root), and otherwise takes in the ignore files it holds: a nested
// .gitignore or .minerignore governs its own subtree.
func (db *DB) skipDir(ctx context.Context, dir, rel string, files map[string]bool) bool {
	if db.Ignore.Skip(path.Base(dir)) {
		return true
	}
	if db.gitignore != nil {
		if db.gitignore.Match(rel, true) {
			return true
		}
		db.gitignore.addListed(ctx, db.Layout.Store, dir, rel, files)
	}
	if db.minerignore != nil {
		if db.minerignore.Match(rel, true) {
			return true
		}
		db.minerignore.addListed(ctx, db.Layout.Store, dir, rel, files)
	}
	return false
}

// underSkipped reports whether p lies in a folder below root the walk left out.
func underSkipped(skipped map[string]bool, root, p string) bool {
	for d := path.Dir(p); d != "." && d != root; d = path.Dir(d) {
		if skipped[d] {
			return true
		}
	}
	return false
}

// relativeToRoot expresses the store path p relative to the walk root, which
// is the form .gitignore rules are written against.
func relativeToRoot(root, p string) string {
	if root == "" {
		return p
	}
	return strings.TrimPrefix(p, root+"/")
}

// isGeneratedFromTempl reports whether p is foo_templ.go, the Go that
// `templ generate` writes next to foo.templ -- only when that source file is
// among files, so a hand-written file that merely ends in _templ.go is kept.
func isGeneratedFromTempl(p string, files map[string]bool) bool {
	const suffix = "_templ.go"
	if !strings.HasSuffix(p, suffix) {
		return false
	}
	return files[strings.TrimSuffix(p, suffix)+".templ"]
}

// Size is how many distinct names and call edges the graph holds.
func (db *DB) Size() (names, edges int) { return len(db.allNames()), len(db.edges) }

// Supports reports whether a code grammar handles the extension of path.
func (db *DB) Supports(path string) bool {
	_, ok := db.engine.Grammars[filepath.Ext(path)]
	return ok
}

// Engine is the parser engine (outline grammars for the knowledge pipeline).
func (db *DB) Engine() *parser.Engine { return db.engine }
