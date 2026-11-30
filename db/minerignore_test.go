package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NewExcludeSet mirrors NewIgnoreSet's own contract test (see ignore_test.go)
// -- the defaults apply unless withDefaults is false, extras add to (never
// replace) the defaults, and it is all just Gitignore-syntax matching under
// the hood.
func TestNewExcludeSet(t *testing.T) {
	t.Run("DefaultsMatchTestPatterns", func(t *testing.T) {
		defaults := NewExcludeSet(true)
		for _, path := range []string{"foo_test.go", "test_foo.py", "foo_test.py", "foo.test.ts", "foo.spec.js", "FooTest.java", "TestFoo.java", "._foo.go", "._.DS_Store"} {
			assert.True(t, defaults.Match(path, false), "the default test patterns should match %q", path)
		}
		assert.False(t, defaults.Match("main.go", false), "the defaults must not match ordinary source files")
	})
	t.Run("ExtrasAddToDefaults", func(t *testing.T) {
		extended := NewExcludeSet(true, "generated.go")
		assert.True(t, extended.Match("generated.go", false), "extras should be added")
		assert.True(t, extended.Match("foo_test.go", false), "extras must not replace the defaults")
	})
	t.Run("WithoutDefaultsOnlyExplicit", func(t *testing.T) {
		replaced := NewExcludeSet(false, "only_this.go")
		assert.False(t, replaced.Match("foo_test.go", false), "withDefaults=false should drop the built-in test patterns")
		assert.True(t, replaced.Match("only_this.go", false), "the explicit pattern should still apply")
	})
	t.Run("NilMatcherMatchesNothing", func(t *testing.T) {
		var nilSet *Gitignore
		assert.False(t, nilSet.Match("foo_test.go", false), "a nil matcher must match nothing")
	})
}

func writeMinerignore(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".minerignore"), []byte(content), 0o644))
}
