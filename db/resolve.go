package db

import (
	"context"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
)

// resolvedCall is the outcome of resolving one "calls" edge's Target back to
// where it actually comes from, instead of the historical "matches by bare
// name only" guess (see db/impact.go's own caveat about that). See
// callTarget for the priority order this follows.
type resolvedCall struct {
	TargetDir  string // resolved package/directory; "" if unresolved or External
	TargetFile string // resolved file, when a specific one could be pinned down within TargetDir; "" otherwise
	External   bool   // Target resolved to an import outside this project (stdlib/3rd-party)

	// Approximate is true only when none of the rules below applied and the
	// caller is left with the old global bare-name match -- see
	// db.nodesNamed / db.Locations for that fallback.
	Approximate bool

	// Interface names the interface (see explainingInterface) that explains
	// WHY this is Approximate, when it does: several of Target own same-
	// named candidates are themselves implementations of a shared
	// interface declaring this method (every backend own Init/Close/Free,
	// in the comment above Rule 6 own example) -- genuine polymorphism, not
	// an unrelated name collision. "" when Approximate is false, or no
	// such interface explains it.
	Interface string
}

// samePackageExts is the set of file extensions whose *language* guarantees
// a directory's files share one namespace with no import needed between
// them -- Go and Java both enforce this: every file in a Go package, or
// every class in a Java package, is automatically visible to every other
// file in that same package, only a *cross*-package reference ever needs
// an import. Every other language db.callTarget handles today (Python,
// Rust, JS/TS, C/C++, Metal) scopes visibility per *file*, not per
// directory -- two files sitting in the same folder still need an
// explicit import/`use`/`#include` to reference each other, so directory
// adjacency alone isn't a safe signal for them the way it is for Go/Java.
// Rule 2b below only fires for this set; every language still gets the
// always-safe same-*file* check in Rule 2a, which needs no such list at
// all -- a function never needs an import to call a sibling declared in
// its own file, in any language there is.
var samePackageExts = map[string]bool{
	".go":    true,
	".templ": true, // a templ file is part of its Go package
	".java":  true,
}

// callTarget resolves edge, whose call site lives in sourceFile, following
// this priority order (see GRAPH-VIEW-PLAN.md §4a for the full reasoning):
//
//  1. Target itself was bound into scope by an unqualified import in
//     sourceFile (Python "from x import Target", JS "import { Target } from
//     ..."). Exact: there's exactly one import that could mean Target.
//     Go has no unqualified imports, so this never fires for a .go call
//     site -- every db.Imports entry for Go carries a package alias.
//  2. Target is defined in the exact same *file* as sourceFile -- always
//     exact, in every language db.callTarget knows about or ever will:
//     nothing needs an import to call a sibling declared right next to it.
//  3. Target is defined somewhere else in the same package/directory as
//     sourceFile, and sourceFile's language is one where that alone
//     grants visibility without an import (see samePackageExts) -- the
//     common case in Go, where most calls are bare because they're
//     calling a sibling in the same package, several files over.
//  4. The call was qualified ("Qualifier.Target(...)") and Qualifier
//     matches a known import alias in sourceFile.
//  5. Nothing above applied, but Target's bare name is defined exactly
//     once anywhere in the whole project -- there was never a real choice
//     to get wrong, so this counts as resolved too, not Approximate.
//     Common for a small, singly-implemented helper (most of them).
//  6. Target's bare name has more than one real definition project-wide
//     (or none at all -- a stdlib/3rd-party method call this project has
//     no source for, like sync.Mutex.Lock) -- a genuine guess, flagged
//     Approximate so a caller (the graph aggregator, a UI tooltip) can say
//     so rather than presenting it as precise.
//
// sourceFile is the caller's best knowledge of where the call happened --
// ordinarily the FilePath of the (usually unique) node named edge.Source.
// When edge.Source is itself ambiguous (rare: the same function name
// defined in more than one file), a caller picking any one of those files
// is no less precise than the code this replaces, so callTarget doesn't
// special-case it.
func (db *DB) callTarget(ctx context.Context, edge *model.Edge, sourceFile string) resolvedCall {
	resolved := db.resolveCall(ctx, edge, sourceFile)
	// A directory is named the way graph node IDs are, with "/", whichever rule
	// found it.
	resolved.TargetDir = filepath.ToSlash(resolved.TargetDir)
	return resolved
}

// resolveCall is callTarget with TargetDir in the OS form of the path.
func (db *DB) resolveCall(ctx context.Context, edge *model.Edge, sourceFile string) resolvedCall {
	imports := db.imports[sourceFile]

	// Rule 1: unqualified import binds Target's own name directly.
	if edge.Qualifier == "" {
		for _, imp := range imports {
			if imp.Alias != "" && imp.Alias == edge.Target {
				return db.resolveImportedTarget(ctx, sourceFile, edge.Target, imp.Path)
			}
		}
	}

	// Rule 2: same file as the call site -- see samePackageExts's own doc
	// comment for why this, unlike rule 3 below, needs no per-language
	// gating at all.
	if sourceFile != "" {
		for _, n := range db.nodesNamed(edge.Target) {
			if n.FilePath == sourceFile {
				return resolvedCall{TargetDir: filepath.Dir(sourceFile), TargetFile: n.FilePath}
			}
		}
	}

	// Rule 3: same package/directory as the call site, for languages whose
	// own rules grant that without an import (samePackageExts) -- everyone
	// else needs rule 4's explicit import to cross even into a sibling
	// file in the very same folder.
	if sourceFile != "" && samePackageExts[filepath.Ext(sourceFile)] {
		dir := filepath.Dir(sourceFile)
		for _, n := range db.nodesNamed(edge.Target) {
			if filepath.Dir(n.FilePath) == dir {
				return resolvedCall{TargetDir: dir, TargetFile: n.FilePath}
			}
		}
	}

	// Rule 4: qualifier matches a known import alias.
	if edge.Qualifier != "" {
		for _, imp := range imports {
			if effectiveAlias(imp) == edge.Qualifier {
				return db.resolveImportedTarget(ctx, sourceFile, edge.Target, imp.Path)
			}
		}
	}

	// Rule 5: unambiguous even without a qualifier or same-package match --
	// there's exactly one real candidate project-wide, so nothing was
	// actually guessed. This is what a plain helper function far from its
	// caller (or a call whose Qualifier is a receiver/local variable, not
	// an import -- callTarget can't tell those apart from bare calls by
	// this point, and doesn't need to: if the target is unambiguous, it
	// doesn't matter which shape the call was written in) resolves to.
	if candidates := db.nodesNamed(edge.Target); len(candidates) == 1 {
		n := candidates[0]
		return resolvedCall{TargetDir: filepath.Dir(n.FilePath), TargetFile: n.FilePath}
	}

	// Rule 6: give up precisely -- either no source for this name exists in
	// the project at all, or it is genuinely ambiguous (several files define
	// it, most often several interchangeable implementations of the same
	// interface method -- e.g. every backend own Init/Close/Free). Naming
	// the interface that explains it, when one does, is what turns "we
	// cannot tell" into "this fans out across every implementation of X,
	// on purpose" -- see explainingInterface.
	return resolvedCall{Approximate: true, Interface: db.explainingInterface(edge.Target)}
}

// interfacesDeclaring returns, sorted, the name of every interface node
// whose own interfaceMethods metadata (see parser.parseBlockEdges own
// InterfaceMethod handling) lists methodName.
func (db *DB) interfacesDeclaring(methodName string) []string {
	db.hydrateAllNodes()
	seen := make(map[string]bool)
	var names []string
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if n.Type != "interface" || seen[n.Name] || n.Metadata["InterfaceMethods"] == "" {
				continue
			}
			for _, m := range strings.Split(n.Metadata["InterfaceMethods"], ",") {
				if m == methodName {
					seen[n.Name] = true
					names = append(names, n.Name)
					break
				}
			}
		}
	}
	sort.Strings(names)
	return names
}

// explainingInterface returns the name of an interface that explains why
// methodName resolves to more than one node, or "" if none does. "Explains"
// means: methodName own candidates own receiver/Scope types are not just
// incidentally same-named -- more than one of them actually fulfills (see
// Implements) a shared interface that declares a method by this name. That
// is what "ambiguous" usually really is on a real codebase (several
// backends each implementing their own Init/Close/Free), as opposed to two
// genuinely unrelated functions that merely happen to share a name -- the
// one case this returns "" for even though interfacesDeclaring found a
// candidate interface, because nothing in the project actually implements
// it both ways.
//
// When more than one interface would qualify, this returns whichever
// interfacesDeclaring (alphabetical) finds first -- same "ambiguous, pick
// one" tradeoff interfaceMethods itself already documents.
func (db *DB) explainingInterface(methodName string) string {
	for _, iface := range db.interfacesDeclaring(methodName) {
		count := 0
		for _, n := range db.nodesNamed(methodName) {
			if n.Scope == "" {
				continue
			}
			if missing, ok := db.implements(n.Scope, iface); ok && len(missing) == 0 {
				count++
			}
		}
		if count > 1 {
			return iface
		}
	}
	return ""
}

// effectiveAlias returns the qualifier code actually uses for imp: its
// explicit alias if it has one, otherwise (Go's `import "fmt"`, with no
// alias token at all) the last segment of its path -- a heuristic, not a
// guarantee: Go permits a package's declared name to differ from its
// path's last segment (`gopkg.in/yaml.v3` declares package "yaml"), and
// getting that exactly right would mean actually parsing the imported
// package. This covers the overwhelming common case without it.
// path.Base (not filepath.Base) is deliberate: import specs are always
// "/"-separated, regardless of host OS.
func effectiveAlias(imp model.Import) string {
	if imp.Alias != "" {
		return imp.Alias
	}
	return path.Base(imp.Path)
}

// resolveImportedTarget turns an import's raw path into a project directory
// (or External) via the language-specific resolver for sourceFile, then
// tries to pin down which file in that directory actually defines
// targetName -- still exact (it's scoped to a directory a real import
// pointed at, not the whole project), just possibly not narrowed to one
// file when targetName isn't found there (e.g. it's unexported and this
// project's indexer hasn't seen it export-qualified, or Qualifier was only
// approximately captured from a longer chain like "a.b.c()" -- see
// go.grammar's InnerCall comment). TargetDir alone is still far better than
// Approximate: it's known to be correct, just not narrowed further.
func (db *DB) resolveImportedTarget(ctx context.Context, sourceFile, targetName, importPath string) resolvedCall {
	dir, external := db.resolveImportPath(ctx, sourceFile, importPath)
	if external || dir == "" {
		return resolvedCall{External: true}
	}
	for _, n := range db.nodesNamed(targetName) {
		if filepath.ToSlash(filepath.Dir(n.FilePath)) == dir {
			return resolvedCall{TargetDir: dir, TargetFile: n.FilePath}
		}
	}
	return resolvedCall{TargetDir: dir}
}

// resolveImportPath dispatches an import path to the resolver for
// sourceFile's language. A language with no resolver yet reports External
// rather than guessing -- an honest "don't know", not a wrong answer.
func (db *DB) resolveImportPath(ctx context.Context, sourceFile, path string) (dir string, external bool) {
	switch filepath.Ext(sourceFile) {
	case ".go", ".templ":
		return db.resolveGoImportPath(ctx, path)
	default:
		return "", true
	}
}
