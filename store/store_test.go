package store

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntry_Name(t *testing.T) {
	t.Run("the root has no name", func(t *testing.T) { assert.Equal(t, "", Entry{}.Name()) })
	t.Run("a file is named by its last element", func(t *testing.T) {
		assert.Equal(t, "SKILL.md", Entry{Path: "skills/go/SKILL.md"}.Name())
	})
	t.Run("a top level folder is named by its path", func(t *testing.T) {
		assert.Equal(t, "top", Entry{Path: "top", Dir: true}.Name())
	})
}

func TestClean(t *testing.T) {
	t.Run("normalises into a store path", func(t *testing.T) {
		for in, want := range map[string]string{
			"":                "",
			"/":               "",
			".":               "",
			"a":               "a",
			"/a/b/":           "a/b",
			`a\b\c.md`:        "a/b/c.md",
			"a//b/./c":        "a/b/c",
			"skills/go/":      "skills/go",
			"./x":             "x",
			"name with space": "name with space",
		} {
			got, err := Clean(in)
			assert.NoError(t, err, in)
			assert.Equal(t, want, got, in)
		}
	})
	t.Run("rejects parents, drives, shares and NUL", func(t *testing.T) {
		for _, in := range []string{"..", "../a", "a/..", "a/../b", `a\..\b`, "C:/x", "c:", "/C:/x", "./c:", `\\srv\share`, "//srv/share", "a\x00b"} {
			_, err := Clean(in)
			assert.ErrorIs(t, err, ErrBadPath, in)
		}
	})
}

func FuzzClean(f *testing.F) {
	for _, s := range []string{"", "/", "a/b", `a\b`, "../a", "a/./b", "C:/x", `\\srv\s`, "a\x00b", "a//b/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		p, err := Clean(in)
		if err != nil {
			return
		}
		assert.False(t, strings.HasPrefix(p, "/"), "no leading slash")
		assert.False(t, strings.HasSuffix(p, "/"), "no trailing slash")
		assert.NotContains(t, p, `\`)
		assert.NotContains(t, p, "\x00")
		assert.LessOrEqual(t, len(p), len(in))
		for _, el := range strings.Split(p, "/") {
			assert.NotEqual(t, "..", el, "never leaves the root")
		}
		again, err := Clean(p)
		assert.NoError(t, err)
		assert.Equal(t, p, again, "a clean path stays as it is")
	})
}

func TestCleanFile(t *testing.T) {
	t.Run("cleans a path", func(t *testing.T) {
		p, err := CleanFile(`/a\b/`)
		require.NoError(t, err)
		assert.Equal(t, "a/b", p)
	})
	t.Run("the root is not allowed", func(t *testing.T) {
		_, err := CleanFile("/")
		assert.ErrorIs(t, err, ErrBadPath)
	})
	t.Run("a bad path is rejected", func(t *testing.T) {
		_, err := CleanFile("../x")
		assert.ErrorIs(t, err, ErrBadPath)
	})
}

func TestCleanMove(t *testing.T) {
	t.Run("cleans both ends", func(t *testing.T) {
		f, to, err := CleanMove("/a/", `b\c`)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b/c"}, []string{f, to})
	})
	t.Run("a move onto itself is rejected", func(t *testing.T) {
		_, _, err := CleanMove("a", "a")
		assert.ErrorIs(t, err, ErrBadPath)
	})
	t.Run("a move into itself is rejected", func(t *testing.T) {
		_, _, err := CleanMove("a", "a/b")
		assert.ErrorIs(t, err, ErrBadPath)
	})
	t.Run("a sibling sharing the name prefix is fine", func(t *testing.T) {
		_, _, err := CleanMove("a", "ab")
		assert.NoError(t, err)
	})
	t.Run("the root is rejected at either end", func(t *testing.T) {
		_, _, err := CleanMove("", "a")
		assert.ErrorIs(t, err, ErrBadPath)
		_, _, err = CleanMove("a", "/")
		assert.ErrorIs(t, err, ErrBadPath)
	})
}
