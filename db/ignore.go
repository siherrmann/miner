package db

import (
	"sort"
	"strings"
)

// defaultIgnoreDirs are the directories a codebase graph is better off
// without: dependency caches, build output, VCS internals, and the agents'
// own bookkeeping.
//
// They are excluded by default rather than by configuration because the
// alternative is worse in a specific way. An index that swallows
// node_modules does not merely get bigger -- every name in every minified
// dependency becomes a legitimate answer to "where is X defined", every
// search hits a thousand vendored copies before the one that matters, and a
// value set built from the graph offers a model twelve hundred variables it
// has no business naming. The failure is silent and looks like the tool
// working.
//
// This is the one list. It used to be three -- cmd/list had its own,
// db/graph had a slightly different one, and the indexer had none at all,
// which is how a directory that every other command knew to skip ended up
// fully indexed anyway.
var defaultIgnoreDirs = []string{
	// Dependencies
	"node_modules", "vendor", "bower_components", ".pnpm-store",
	// Build output
	"dist", "build", "target", ".next", "out", ".output",
	// Language caches
	"__pycache__", ".venv", "venv", ".tox", ".mypy_cache", ".pytest_cache",
	// Tooling
	".git", ".svn", ".hg", ".cache", "coverage", ".gradle", ".idea", ".vscode",
	// The agents' own state
	".miner", ".coder", ".claude", ".agents", ".knowledge",
}

// IgnoreSet decides which directories a walk descends into.
//
// The zero value ignores nothing, which is what makes it safe to pass around
// -- a caller that has not thought about exclusions gets today's behaviour
// rather than a surprise. Use NewIgnoreSet for the defaults.
type IgnoreSet map[string]bool

// NewIgnoreSet builds the set a walk should use: the defaults unless
// withDefaults is false, plus extra.
//
// The two knobs are separate because they answer different questions. Adding
// to the defaults is the common case -- a project with its own generated
// directory. Replacing them outright is rare but real: indexing a dependency
// tree on purpose, or a repository whose "vendor" directory is hand-written
// source.
func NewIgnoreSet(withDefaults bool, extra ...string) IgnoreSet {
	set := IgnoreSet{}
	if withDefaults {
		for _, dir := range defaultIgnoreDirs {
			set[dir] = true
		}
	}
	for _, dir := range extra {
		for _, part := range strings.Split(dir, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				set[trimmed] = true
			}
		}
	}
	return set
}

// Skip reports whether a directory with this base name should not be
// descended into. Matching is on the base name rather than the path, because
// what makes node_modules worth skipping is true of every node_modules in
// the tree, not only the one at the root.
func (s IgnoreSet) Skip(name string) bool {
	if len(s) == 0 {
		return false
	}
	return s[name]
}

// Names lists the set, sorted, for reporting what a walk will leave out.
// Telling someone what was skipped is most of what makes an exclusion
// intuitive: a file that is silently missing from an index is indistinguish-
// able from one the parser failed on.
func (s IgnoreSet) Names() []string {
	out := make([]string, 0, len(s))
	for name := range s {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
