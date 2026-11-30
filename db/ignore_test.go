package db

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewIgnoreSet(t *testing.T) {
	t.Run("DefaultsAndExtras", func(t *testing.T) {
		defaults := NewIgnoreSet(true)
		for _, dir := range []string{"node_modules", "dist", ".venv", "target", ".git"} {
			assert.True(t, defaults.Skip(dir), "the defaults should skip %q", dir)
		}
		assert.False(t, defaults.Skip("core"), "the defaults must not skip ordinary source directories")

		// Extras add to the defaults, which is the common case: a project with
		// its own generated directory.
		extended := NewIgnoreSet(true, "generated", "a,b")
		for _, name := range []string{"generated", "a", "b"} {
			assert.True(t, extended.Skip(name), "extras should be added, comma-separated or repeated: %s", name)
		}
		assert.True(t, extended.Skip("node_modules"), "extras must not replace the defaults")

		// Replacing them outright is rare but real -- indexing a dependency tree
		// on purpose, or a repository whose vendor/ is hand-written source.
		replaced := NewIgnoreSet(false, "only-this")
		assert.False(t, replaced.Skip("node_modules"), "--no-default-ignores should drop the built-in list")
		assert.True(t, replaced.Skip("only-this"), "the explicit list should still apply")

		// The zero value ignores nothing, so a DB built without thinking about
		// exclusions behaves as it always did.
		var zero IgnoreSet
		assert.False(t, zero.Skip("node_modules"), "the zero value must ignore nothing")
	})
}

func TestIgnoreSet_Skip(t *testing.T) {
	tests := []struct {
		name string
		set  IgnoreSet
		dir  string
		want bool
	}{
		{"ListedName", NewIgnoreSet(true), "node_modules", true},
		{"UnlistedName", NewIgnoreSet(true), "src", false},
		{"MatchIsOnTheBaseNameOnly", NewIgnoreSet(true), "a/node_modules", false},
		{"ExtraNames", NewIgnoreSet(false, "gen"), "gen", true},
		{"NilSetIgnoresNothing", nil, "node_modules", false},
		{"EmptySetIgnoresNothing", IgnoreSet{}, "node_modules", false},
		{"CaseSensitive", NewIgnoreSet(true), "Node_Modules", false},
		{"EmptyName", NewIgnoreSet(true), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.set.Skip(tt.dir))
		})
	}
}

func TestIgnoreSet_Names(t *testing.T) {
	t.Run("SortedAndComplete", func(t *testing.T) {
		names := NewIgnoreSet(false, "zeta", "alpha", "mid").Names()
		assert.Equal(t, []string{"alpha", "mid", "zeta"}, names)
	})
	t.Run("DefaultsAreAllListed", func(t *testing.T) {
		names := NewIgnoreSet(true).Names()
		assert.ElementsMatch(t, defaultIgnoreDirs, names)
		assert.True(t, sort.StringsAreSorted(names))
	})
	t.Run("EmptySetGivesAnEmptySlice", func(t *testing.T) {
		assert.Empty(t, IgnoreSet{}.Names())
		assert.NotNil(t, IgnoreSet(nil).Names())
	})
}
