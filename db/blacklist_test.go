package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBlacklist(t *testing.T) {
	t.Run("reads one pattern per line, without comments and blank lines", func(t *testing.T) {
		bl, err := parseBlacklist("# comment\n\nsecrets/.*\n\\.env$\n")
		require.NoError(t, err)
		require.Error(t, bl.Check("secrets/token.txt"))
		require.Error(t, bl.Check(".env"))
		require.NoError(t, bl.Check("Makefile"), "a file replaces the defaults, it does not add to them")
	})
	t.Run("a line longer than a scanner buffer does not drop the patterns after it", func(t *testing.T) {
		long := "^" + strings.Repeat("x", 70000) + "$"
		bl, err := parseBlacklist(long + "\n(^|/)secret$\n")
		require.NoError(t, err)
		assert.True(t, bl.Matches("a/secret"))
	})
	t.Run("a bad pattern is an error", func(t *testing.T) {
		_, err := parseBlacklist("[unclosed\n")
		assert.ErrorContains(t, err, "invalid blacklist pattern")
	})
}

// FuzzParseBlacklist reads arbitrary blacklist files: a bad pattern is an
// error, never a panic, and every pattern kept is one line of the file.
func FuzzParseBlacklist(f *testing.F) {
	f.Add("(^|/)Makefile$\n")
	f.Add("# comment\n\n\\.env$\n")
	f.Add("[unclosed\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, content string) {
		bl, err := parseBlacklist(content)
		if err != nil {
			return
		}
		assert.LessOrEqual(t, len(bl.Sources()), strings.Count(content, "\n")+1)
		bl.Matches("a/b.go")
	})
}

func TestCompileBlacklist(t *testing.T) {
	t.Run("keeps the patterns in order", func(t *testing.T) {
		bl, err := compileBlacklist([]string{"a", "b"})
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, bl.Sources())
	})
	t.Run("a bad pattern is an error", func(t *testing.T) {
		_, err := compileBlacklist([]string{"("})
		assert.Error(t, err)
	})
}

func TestLoadBlacklistFor(t *testing.T) {
	t.Run("without a file the defaults and the data folder are protected", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		l.Dir = ".coder"
		bl, err := LoadBlacklistFor(t.Context(), l)
		require.NoError(t, err)
		assert.Error(t, bl.Check("Makefile"))
		assert.Error(t, bl.Check("sub/dir/Makefile"))
		assert.Error(t, bl.Check("build.sh"))
		assert.NoError(t, bl.Check("Makefile.md"), "the pattern is anchored")
		assert.Error(t, bl.Check(".coder/descriptors"))
		assert.NoError(t, bl.Check("core/agent/run.go"))
		assert.Equal(t, append(append([]string{}, defaultPatterns...), l.ProtectedPattern()), bl.Sources())
	})
	t.Run("the file of the store replaces the defaults", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		writeStore(t, l.Store, map[string]string{l.Blacklist(): "secrets/.*\n"})
		bl, err := LoadBlacklistFor(t.Context(), l)
		require.NoError(t, err)
		assert.Error(t, bl.Check("secrets/a"))
		assert.NoError(t, bl.Check("Makefile"))
	})
	t.Run("a bad pattern in the file is an error", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		writeStore(t, l.Store, map[string]string{l.Blacklist(): "[unclosed\n"})
		_, err := LoadBlacklistFor(t.Context(), l)
		assert.Error(t, err)
	})
	t.Run("an incomplete layout is refused", func(t *testing.T) {
		_, err := LoadBlacklistFor(t.Context(), Layout{})
		assert.Error(t, err)
	})
}

func TestBlacklist_Check(t *testing.T) {
	t.Run("NilAllowsEverything", func(t *testing.T) {
		var bl *Blacklist
		require.NoError(t, bl.Check("Makefile"))
	})
	t.Run("names the pattern a path matches", func(t *testing.T) {
		assert.ErrorContains(t, denyMakefiles(t).Check("Makefile"), "Makefile$")
	})
}

func TestBlacklist_Match(t *testing.T) {
	t.Run("the pattern a path matches", func(t *testing.T) {
		pattern, ok := denyMakefiles(t).Match("sub/Makefile")
		assert.True(t, ok)
		assert.Contains(t, pattern, "Makefile$")
	})
	t.Run("none for a path that is not blacklisted, none for a nil blacklist", func(t *testing.T) {
		_, ok := denyMakefiles(t).Match("main.go")
		assert.False(t, ok)
		var bl *Blacklist
		_, ok = bl.Match("Makefile")
		assert.False(t, ok)
	})
}

func TestBlacklist_Matches(t *testing.T) {
	bl := denyMakefiles(t)

	tests := []struct {
		name string
		bl   *Blacklist
		path string
		want bool
	}{
		{"BlacklistedPath", bl, "sub/Makefile", true},
		{"AllowedPath", bl, "main.go", false},
		{"NilBlacklistMatchesNothing", nil, "Makefile", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.bl.Matches(tt.path))
		})
	}
}

func TestBlacklist_Sources(t *testing.T) {
	t.Run("NilIsEmpty", func(t *testing.T) {
		var bl *Blacklist
		assert.Empty(t, bl.Sources())
	})
	t.Run("ReturnsPatternTextInFileOrder", func(t *testing.T) {
		bl, err := parseBlacklist("# c\nsecrets/.*\n\n" + `\.env$` + "\n")
		require.NoError(t, err)
		assert.Equal(t, []string{"secrets/.*", `\.env$`}, bl.Sources())
	})
}

func TestWriteDefaultBlacklist(t *testing.T) {
	t.Run("creates the file with the defaults", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		require.NoError(t, WriteDefaultBlacklist(t.Context(), l))
		content := readStore(t, l.Store, l.Blacklist())
		assert.Contains(t, content, "# miner blacklist")
		bl, err := parseBlacklist(content)
		require.NoError(t, err)
		assert.Equal(t, defaultPatterns, bl.Sources(), "the written file must load back to the defaults")
	})
	t.Run("does not clobber an existing file", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		writeStore(t, l.Store, map[string]string{l.Blacklist(): "mine\n"})
		require.NoError(t, WriteDefaultBlacklist(t.Context(), l))
		assert.Equal(t, "mine\n", readStore(t, l.Store, l.Blacklist()))
	})
	t.Run("an incomplete layout is refused", func(t *testing.T) {
		assert.Error(t, WriteDefaultBlacklist(t.Context(), Layout{}))
	})
}

func TestDB_checkTreeBlacklist(t *testing.T) {
	st := newStore(t)
	writeStore(t, st, map[string]string{"d/a.go": "package a", "d/sub/Makefile": "all:", "clean/a.go": "package a"})
	database := dbOn(t, st)

	t.Run("NilBlacklistAllowsEverything", func(t *testing.T) {
		database.Blacklist = nil
		blocked, err := database.checkTreeBlacklist(t.Context(), "d")
		require.NoError(t, err)
		assert.Empty(t, blocked)
	})
	t.Run("ReturnsTheFirstBlacklistedFile", func(t *testing.T) {
		database.Blacklist = denyMakefiles(t)
		blocked, err := database.checkTreeBlacklist(t.Context(), "d")
		require.NoError(t, err)
		assert.Equal(t, "d/sub/Makefile", blocked)
	})
	t.Run("CleanTreeReturnsEmpty", func(t *testing.T) {
		database.Blacklist = denyMakefiles(t)
		blocked, err := database.checkTreeBlacklist(t.Context(), "clean")
		require.NoError(t, err)
		assert.Empty(t, blocked)
	})
	t.Run("MissingDirectoryIsAnError", func(t *testing.T) {
		database.Blacklist = denyMakefiles(t)
		_, err := database.checkTreeBlacklist(t.Context(), "missing")
		assert.Error(t, err)
	})
}

// denyMakefiles is a blacklist of Makefiles only.
func denyMakefiles(t *testing.T) *Blacklist {
	t.Helper()
	bl, err := parseBlacklist(`(^|/)Makefile$` + "\n")
	require.NoError(t, err)
	return bl
}
