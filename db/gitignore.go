package db

import (
	"context"
	"path"
	"strings"

	"github.com/siherrmann/miner/store"
)

// Gitignore matches paths against a repository's .gitignore rules.
//
// It is here because a project has already said which of its files are not
// source, and saying it twice is how the two answers drift apart. Reusing
// that answer also closes a hole a hand-written directory list cannot: build
// output is merely noisy, but a .env or a credentials file is something an
// agent should not be able to find by searching for a key name. Those are
// gitignored in every project that has them, and in none of the noise lists
// anyone would think to write.
//
// The implementation covers what real .gitignore files use -- negation,
// anchoring, directory-only rules, *, ?, ** and nested files -- because the
// subset is not optional. Two repositories in this very workspace open with
//
//	*
//	!*/
//	!*.*
//
// which ignores everything and then re-includes directories and anything
// with a dot in its name. A matcher without negation would refuse to index
// them entirely, and would look like it was working.
//
// The same type and matching engine also serve .minerignore (see
// minerignore.go) and the default test-file patterns / --exclude flag: they
// are semantically distinct from .gitignore (a file can be tracked in git and
// still excluded from miner's index), but the glob syntax is identical, so
// there is no reason to write it twice.
type Gitignore struct {
	rules []gitignoreRule

	// filename is the ignore file this matcher reads from each directory it
	// visits via AddFile. "" means ".gitignore" -- the historical default,
	// so every existing caller of AddFile sees no behaviour
	// change. LoadMinerignore sets it to ".minerignore" so miner's own,
	// semantically distinct exclude file is read by exactly the same
	// matcher/walk logic instead of a second glob engine.
	filename string
}

// gitignoreRule is one pattern line of an ignore file.
type gitignoreRule struct {
	// base is the directory the rule was declared in, relative to the
	// repository root and slash-separated. Empty for the root file.
	base string
	// pattern is the rule with its markers stripped.
	pattern string
	// negate re-includes a path an earlier rule excluded.
	negate bool
	// dirOnly means the rule only matches directories (a trailing slash).
	dirOnly bool
	// rooted means the pattern is anchored to base rather than matching a
	// basename at any depth -- git's rule is that a pattern containing a
	// slash anywhere but its end is anchored.
	rooted bool
}

// ignoreFilename is the name AddFile looks for in a directory: g.filename if
// set, ".gitignore" otherwise.
func (g *Gitignore) ignoreFilename() string {
	if g.filename != "" {
		return g.filename
	}
	return ".gitignore"
}

// AddFile merges the ignore file (.gitignore, or whatever g.filename says --
// see LoadMinerignore) in the store folder dir, whose path relative to the
// repository root is base. Nested files apply to their own subtree, which is
// what git does and what lets a vendored directory carry its own rules. A
// file that cannot be read adds nothing.
func (g *Gitignore) AddFile(ctx context.Context, st store.Store, dir, base string) {
	content, err := st.Read(ctx, path.Join(dir, g.ignoreFilename()))
	if err != nil {
		return
	}
	g.addContent(string(content), base)
}

// addContent merges the lines of an ignore file declared in base.
func (g *Gitignore) addContent(content, base string) {
	for _, line := range strings.Split(content, "\n") {
		if rule, ok := parseGitignoreLine(strings.TrimSuffix(line, "\r"), base); ok {
			g.rules = append(g.rules, rule)
		}
	}
}

// addListed is AddFile for a walk that knows its files: the ignore file is
// read only when files holds it, which spares a request per folder on S3.
func (g *Gitignore) addListed(ctx context.Context, st store.Store, dir, base string, files map[string]bool) {
	if files[path.Join(dir, g.ignoreFilename())] {
		g.AddFile(ctx, st, dir, base)
	}
}

// AddPatterns appends rules parsed directly from patterns -- gitignore-syntax
// lines, exactly as a .gitignore/.minerignore file would contain -- rather
// than read from a file. Used for the default test-file patterns and the
// --exclude flag (see minerignore.go), so both go through the identical
// matching engine .minerignore itself uses instead of a second, parallel
// notion of "excluded".
func (g *Gitignore) AddPatterns(patterns []string, base string) {
	for _, p := range patterns {
		if rule, ok := parseGitignoreLine(p, base); ok {
			g.rules = append(g.rules, rule)
		}
	}
}

// Empty reports whether any rule was loaded.
func (g *Gitignore) Empty() bool { return g == nil || len(g.rules) == 0 }

// parseGitignoreLine parses one line of an ignore file declared in base; ok is
// false for blank lines and comments.
func parseGitignoreLine(line, base string) (gitignoreRule, bool) {
	trimmed := strings.TrimRight(line, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return gitignoreRule{}, false
	}

	rule := gitignoreRule{base: base}
	if strings.HasPrefix(trimmed, "!") {
		rule.negate = true
		trimmed = trimmed[1:]
	}
	// An escaped leading # or ! is a literal one.
	if strings.HasPrefix(trimmed, `\#`) || strings.HasPrefix(trimmed, `\!`) {
		trimmed = trimmed[1:]
	}
	if strings.HasSuffix(trimmed, "/") {
		rule.dirOnly = true
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "" {
		return gitignoreRule{}, false
	}

	// git: a pattern with a slash anywhere but the end is relative to the
	// .gitignore's own directory; one without matches a basename at any
	// depth.
	if strings.HasPrefix(trimmed, "/") {
		rule.rooted = true
		trimmed = strings.TrimPrefix(trimmed, "/")
	} else if strings.Contains(trimmed, "/") {
		rule.rooted = true
	}

	rule.pattern = trimmed
	return rule, true
}

// Match reports whether rel -- a slash-separated path relative to the
// repository root -- is ignored.
//
// The last matching rule wins, which is the whole of git's negation
// semantics and the reason this cannot short-circuit on the first hit.
func (g *Gitignore) Match(rel string, isDir bool) bool {
	if g == nil {
		return false
	}

	ignored := false
	for i := range g.rules {
		rule := &g.rules[i]
		if rule.dirOnly && !isDir {
			continue
		}
		scoped, ok := rule.scope(rel)
		if !ok {
			continue
		}
		if rule.matches(scoped) {
			ignored = !rule.negate
		}
	}
	return ignored
}

// scope returns rel relative to the rule's own directory, and whether the
// rule applies to it at all.
func (r *gitignoreRule) scope(rel string) (string, bool) {
	if r.base == "" {
		return rel, true
	}
	if !strings.HasPrefix(rel, r.base+"/") {
		return "", false
	}
	return strings.TrimPrefix(rel, r.base+"/"), true
}

// matches tests one path against one pattern.
func (r *gitignoreRule) matches(rel string) bool {
	if r.rooted {
		return matchPath(r.pattern, rel)
	}
	// An unanchored pattern matches the basename at any depth -- and also
	// any parent directory of the path, since git ignores everything beneath
	// an ignored directory.
	for _, segment := range strings.Split(rel, "/") {
		if matchSegment(r.pattern, segment) {
			return true
		}
	}
	return false
}

// matchPath matches an anchored pattern, honouring ** as "any number of
// path segments" and * as "anything within one segment".
func matchPath(pattern, rel string) bool {
	patternParts := strings.Split(pattern, "/")
	pathParts := strings.Split(rel, "/")
	return matchParts(patternParts, pathParts)
}

// matchParts matches path segments against pattern segments, where "**"
// matches any number of segments.
func matchParts(pattern, parts []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			// Consume any number of segments, including none.
			if len(pattern) == 1 {
				return true
			}
			for i := 0; i <= len(parts); i++ {
				if matchParts(pattern[1:], parts[i:]) {
					return true
				}
			}
			return false
		}
		if len(parts) == 0 {
			return false
		}
		if !matchSegment(pattern[0], parts[0]) {
			return false
		}
		pattern, parts = pattern[1:], parts[1:]
	}
	// A pattern that ran out still matches a longer path: git ignores
	// everything beneath an ignored directory.
	return true
}

// matchSegment matches one path segment against one pattern segment, with *
// and ? confined to the segment -- which is what path.Match already does.
func matchSegment(pattern, segment string) bool {
	if pattern == "*" || pattern == segment {
		return true
	}
	ok, err := path.Match(pattern, segment)
	return err == nil && ok
}
