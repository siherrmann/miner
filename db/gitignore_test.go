package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siherrmann/miner/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitignore_Match(t *testing.T) {
	t.Run("Basics", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, `
# a comment

node_modules/
*.log
/build
docs/generated
.env
`)
		g := loadGitignore(t.Context(), folderStore(t, root), "")

		for _, test := range []struct {
			path   string
			isDir  bool
			want   bool
			reason string
		}{
			{"node_modules", true, true, "a directory rule"},
			{"node_modules", false, false, "a trailing slash means directories only"},
			{"src/node_modules", true, true, "an unanchored rule matches at any depth"},
			{"src/app.log", false, true, "a basename glob matches at any depth"},
			{"build", true, true, "a leading slash anchors to the root"},
			{"src/build", true, false, "and so does not match deeper"},
			{"docs/generated", true, true, "a rule with a slash is anchored"},
			{"other/docs/generated", true, false, "and does not float"},
			{".env", false, true, "the case this is really for"},
			{"src/main.go", false, false, "ordinary source is untouched"},
		} {
			assert.Equal(t, test.want, g.Match(test.path, test.isDir), "Match(%q, dir=%v) = %v, want %v -- %s", test.path, test.isDir, g.Match(test.path, test.isDir), test.want, test.reason)
		}
	})
	// The case that decides whether this can be a default at all. Two
	// repositories in this workspace open with "ignore everything, then
	// re-include", and a matcher without negation would refuse to index them
	// entirely while looking like it was working.
	t.Run("WhitelistStyle", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, `
*
!*/
!*.*
!Makefile
!LICENSE
*.test
`)
		g := loadGitignore(t.Context(), folderStore(t, root), "")

		for _, test := range []struct {
			path  string
			isDir bool
			want  bool
		}{
			{"core", true, false},             // !*/ re-includes directories
			{"core/runner.go", false, false},  // !*.* re-includes dotted names
			{"Makefile", false, false},        // explicitly re-included
			{"LICENSE", false, false},         // explicitly re-included
			{"somebinary", false, true},       // no dot, never re-included
			{"core/engine.test", false, true}, // re-included by !*.*, then ignored again
		} {
			assert.Equal(t, test.want, g.Match(test.path, test.isDir), "Match(%q, dir=%v) = %v, want %v", test.path, test.isDir, g.Match(test.path, test.isDir), test.want)
		}
	})
	// Later rules win, which is the whole of git's negation semantics.
	t.Run("LastRuleWins", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "vendor/\n!vendor/mylib/\n")
		g := loadGitignore(t.Context(), folderStore(t, root), "")

		assert.True(t, g.Match("vendor", true), "vendor should be ignored")
		assert.False(t, g.Match("vendor/mylib", true), "the negation should re-include vendor/mylib")
	})
	t.Run("DoubleStar", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "a/**/c\n**/dist\n")
		g := loadGitignore(t.Context(), folderStore(t, root), "")

		for _, test := range []struct {
			path string
			want bool
		}{
			{"a/c", true},
			{"a/b/c", true},
			{"a/b/x/c", true},
			{"z/c", false},
			{"deep/nested/dist", true},
		} {
			assert.Equal(t, test.want, g.Match(test.path, true), "Match(%q) = %v, want %v", test.path, g.Match(test.path, true), test.want)
		}
	})
	// A nested .gitignore applies to its own subtree and nothing above it.
	t.Run("NestedFile", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "root-only\n")
		writeGitignore(t, filepath.Join(root, "sub"), "local\n")

		g := loadGitignore(t.Context(), folderStore(t, root), "")
		g.AddFile(t.Context(), folderStore(t, root), "sub", "sub")

		assert.True(t, g.Match("sub/local", false), "a nested rule should apply inside its own directory")
		assert.False(t, g.Match("local", false), "a nested rule must not apply above its own directory")
		assert.True(t, g.Match("sub/root-only", false), "a root rule still applies inside subdirectories")
	})
}

func TestGitignore_ignoreFilename(t *testing.T) {
	t.Run("defaults to .gitignore and keeps the name it was loaded with", func(t *testing.T) {
		assert.Equal(t, ".gitignore", (&Gitignore{}).ignoreFilename(), "the historical default")
		assert.Equal(t, ".minerignore", (&Gitignore{filename: ".minerignore"}).ignoreFilename())
		assert.Equal(t, ".gitignore", loadGitignore(t.Context(), newStore(t), "").ignoreFilename())
	})
}

func TestGitignore_AddFile(t *testing.T) {
	t.Run("NestedFileAppliesOnlyToItsOwnSubtree", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "*.log\n")
		writeGitignore(t, filepath.Join(root, "vendor"), "generated/\n")
		g := loadGitignore(t.Context(), folderStore(t, root), "")
		g.AddFile(t.Context(), folderStore(t, root), "vendor", "vendor")

		assert.True(t, g.Match("vendor/generated", true))
		assert.False(t, g.Match("generated", true), "the nested rule does not leak to the root")
		assert.True(t, g.Match("anywhere/x.log", false), "the root rule still applies")
	})
	t.Run("MissingFileAddsNothing", func(t *testing.T) {
		g := &Gitignore{}
		g.AddFile(t.Context(), newStore(t), "sub", "sub")
		assert.True(t, g.Empty())
	})
	t.Run("CommentsAndBlanksAreSkipped", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "# only a comment\n\n   \n")
		g := &Gitignore{}
		g.AddFile(t.Context(), folderStore(t, root), "", "")
		assert.True(t, g.Empty())
	})
	t.Run("ReadsTheConfiguredFilename", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "git_only\n")
		g := &Gitignore{filename: ".minerignore"}
		g.AddFile(t.Context(), folderStore(t, root), "", "")
		assert.True(t, g.Empty())
	})
}

func TestGitignore_addContent(t *testing.T) {
	t.Run("windows line ends are no part of a rule", func(t *testing.T) {
		g := &Gitignore{}
		g.addContent("a.log\r\nb/\r\n", "")
		assert.True(t, g.Match("a.log", false))
		assert.True(t, g.Match("b", true))
	})
}

func TestGitignore_addListed(t *testing.T) {
	st := newStore(t)
	writeStore(t, st, map[string]string{"sub/.gitignore": "x\n"})
	t.Run("reads a listed ignore file", func(t *testing.T) {
		g := &Gitignore{}
		g.addListed(t.Context(), st, "sub", "sub", map[string]bool{"sub/.gitignore": true})
		assert.True(t, g.Match("sub/x", false))
	})
	t.Run("an ignore file the walk did not list is not read", func(t *testing.T) {
		g := &Gitignore{}
		g.addListed(t.Context(), st, "sub", "sub", map[string]bool{})
		assert.True(t, g.Empty())
	})
}

func TestGitignore_AddPatterns(t *testing.T) {
	t.Run("ParsesEachLine", func(t *testing.T) {
		g := &Gitignore{}
		g.AddPatterns([]string{"*.tmp", "# comment", "", "build/"}, "")
		assert.True(t, g.Match("a.tmp", false))
		assert.True(t, g.Match("build", true))
		assert.False(t, g.Match("build", false), "a trailing slash means directories only")
		assert.Len(t, g.rules, 2)
	})
	t.Run("BaseScopesTheRules", func(t *testing.T) {
		g := &Gitignore{}
		g.AddPatterns([]string{"*.tmp"}, "sub")
		assert.True(t, g.Match("sub/a.tmp", false))
		assert.False(t, g.Match("a.tmp", false))
	})
	t.Run("AppendsToExistingRules", func(t *testing.T) {
		g := &Gitignore{}
		g.AddPatterns([]string{"a"}, "")
		g.AddPatterns([]string{"b"}, "")
		assert.Len(t, g.rules, 2)
	})
	t.Run("NilSliceIsNoop", func(t *testing.T) {
		g := &Gitignore{}
		g.AddPatterns(nil, "")
		assert.True(t, g.Empty())
	})
}

func TestGitignore_Empty(t *testing.T) {
	t.Run("nil and patternless matchers are empty, one with a pattern is not", func(t *testing.T) {
		var nilMatcher *Gitignore
		assert.True(t, nilMatcher.Empty())
		assert.True(t, (&Gitignore{}).Empty())
		g := &Gitignore{}
		g.AddPatterns([]string{"x"}, "")
		assert.False(t, g.Empty())
	})
}

func TestParseGitignoreLine(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		base   string
		wantOK bool
		want   gitignoreRule
	}{
		{"PlainName", "foo", "", true, gitignoreRule{pattern: "foo"}},
		{"BlankLine", "", "", false, gitignoreRule{}},
		{"OnlyWhitespace", "  \t", "", false, gitignoreRule{}},
		{"Comment", "# note", "", false, gitignoreRule{}},
		{"Negation", "!keep.txt", "", true, gitignoreRule{pattern: "keep.txt", negate: true}},
		{"DirectoryOnly", "build/", "", true, gitignoreRule{pattern: "build", dirOnly: true}},
		{"LeadingSlashAnchors", "/build", "", true, gitignoreRule{pattern: "build", rooted: true}},
		{"InnerSlashAnchors", "docs/generated", "", true, gitignoreRule{pattern: "docs/generated", rooted: true}},
		{"TrailingSlashAloneDoesNotAnchor", "docs/", "", true, gitignoreRule{pattern: "docs", dirOnly: true}},
		{"EscapedHashIsLiteral", `\#file`, "", true, gitignoreRule{pattern: "#file"}},
		{"EscapedBangIsLiteral", `\!file`, "", true, gitignoreRule{pattern: "!file"}},
		{"TrailingSpacesAreTrimmed", "foo  \t", "", true, gitignoreRule{pattern: "foo"}},
		{"BaseIsRecorded", "foo", "sub", true, gitignoreRule{base: "sub", pattern: "foo"}},
		{"BareSlashIsNothing", "/", "", false, gitignoreRule{}},
		{"NegatedDirOnlyAnchored", "!/out/", "", true, gitignoreRule{pattern: "out", negate: true, dirOnly: true, rooted: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseGitignoreLine(tt.line, tt.base)
			assert.Equal(t, tt.wantOK, ok)
			if tt.wantOK {
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestGitignoreRule_scope(t *testing.T) {
	tests := []struct {
		name   string
		base   string
		rel    string
		want   string
		wantOK bool
	}{
		{"RootRuleSeesEverything", "", "a/b.go", "a/b.go", true},
		{"InsideBase", "vendor", "vendor/x/y.go", "x/y.go", true},
		{"OutsideBase", "vendor", "src/y.go", "", false},
		{"BaseItselfIsNotInside", "vendor", "vendor", "", false},
		{"SharedPrefixIsNotInside", "vendor", "vendored/x.go", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &gitignoreRule{base: tt.base}
			got, ok := r.scope(tt.rel)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestGitignoreRule_matches(t *testing.T) {
	tests := []struct {
		name string
		rule gitignoreRule
		rel  string
		want bool
	}{
		{"UnanchoredMatchesBasenameAtAnyDepth", gitignoreRule{pattern: "*.log"}, "a/b/c.log", true},
		{"UnanchoredMatchesAParentDirectory", gitignoreRule{pattern: "node_modules"}, "x/node_modules/pkg/index.js", true},
		{"UnanchoredNoMatch", gitignoreRule{pattern: "*.log"}, "a/b/c.txt", false},
		{"AnchoredMatchesFromBase", gitignoreRule{pattern: "build", rooted: true}, "build/out.o", true},
		{"AnchoredDoesNotMatchDeeper", gitignoreRule{pattern: "build", rooted: true}, "src/build/out.o", false},
		{"AnchoredWithDoubleStar", gitignoreRule{pattern: "docs/**/gen", rooted: true}, "docs/a/b/gen", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rule.matches(tt.rel))
		})
	}
}

func TestMatchPath(t *testing.T) {
	tests := []struct {
		name, pattern, rel string
		want               bool
	}{
		{"ExactFile", "a/b.go", "a/b.go", true},
		{"StarStaysInOneSegment", "a/*.go", "a/b.go", true},
		{"StarDoesNotCrossSegments", "a/*.go", "a/b/c.go", false},
		{"PatternRunsOutMatchesBeneath", "a", "a/b/c.go", true},
		{"MismatchedSegment", "a/b", "a/c", false},
		{"DoubleStarMatchesDepth", "**/c.go", "a/b/c.go", true},
		{"DoubleStarMatchesNone", "a/**/c.go", "a/c.go", true},
		{"TrailingDoubleStarMatchesAnything", "a/**", "a/b/c", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchPath(tt.pattern, tt.rel))
		})
	}
}

func TestMatchParts(t *testing.T) {
	split := func(s string) []string { return strings.Split(s, "/") }
	tests := []struct {
		name, pattern, path string
		want                bool
	}{
		{"EqualLengths", "a/b", "a/b", true},
		{"PathTooShort", "a/b/c", "a/b", false},
		{"PathLongerStillMatches", "a/b", "a/b/c", true},
		{"LeadingDoubleStar", "**/x", "p/q/x", true},
		{"MiddleDoubleStarSkipsSegments", "a/**/z", "a/m/n/z", true},
		{"MiddleDoubleStarNeedsTheTail", "a/**/z", "a/m/n/y", false},
		{"ConsecutiveDoubleStars", "**/**/x", "p/x", true},
		{"QuestionMarkIsOneChar", "a?c", "abc", true},
		{"QuestionMarkDoesNotMatchTwo", "a?c", "abbc", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchParts(split(tt.pattern), split(tt.path)))
		})
	}
}

func TestMatchSegment(t *testing.T) {
	tests := []struct {
		name, pattern, segment string
		want                   bool
	}{
		{"Star", "*", "anything", true},
		{"Exact", "go.mod", "go.mod", true},
		{"Glob", "*.go", "main.go", true},
		{"GlobMiss", "*.go", "main.rs", false},
		{"CharacterClass", "[ab].txt", "a.txt", true},
		{"CharacterClassMiss", "[ab].txt", "c.txt", false},
		{"MalformedPatternMatchesNothing", "[", "x", false},
		{"MalformedPatternStillMatchesItself", "[", "[", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchSegment(tt.pattern, tt.segment))
		})
	}
}

func writeGitignore(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(content), 0o644))
}

// FuzzGitignore_Match parses an arbitrary ignore file and matches an arbitrary
// path against it: never a panic.
func FuzzGitignore_Match(f *testing.F) {
	f.Add("*.log\n!keep.log\nbuild/\n/root\n**/deep/**\n", "a/b/keep.log", false)
	f.Add("a/**/b\n\\#x\n[abc]?\n", "a/x/y/b", true)
	f.Add("", "", false)
	f.Fuzz(func(t *testing.T, content, rel string, isDir bool) {
		g := &Gitignore{}
		g.AddPatterns(strings.Split(content, "\n"), "")
		assert.LessOrEqual(t, len(g.rules), strings.Count(content, "\n")+1)
		g.Match(rel, isDir)
	})
}

// loadGitignore is the matcher of the .gitignore in the store folder root, as
// a walk starts it.
func loadGitignore(ctx context.Context, st store.Store, root string) *Gitignore {
	g := &Gitignore{}
	g.AddFile(ctx, st, root, "")
	return g
}
