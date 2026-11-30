package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileMatcher(t *testing.T) {
	tests := []struct {
		name, pattern, rel string
		want               bool
	}{
		{"an extension matches the end of the name", ".md", "docs/Guide.MD", true},
		{"an extension does not match the middle", ".md", "a.md.txt", false},
		{"a glob without a slash matches the file name", "*_test.go", "core/run_test.go", true},
		{"a glob without a slash does not match a folder", "core*", "core/run.go", false},
		{"a glob with a slash matches the whole path", "core/*/run.go", "core/agent/run.go", true},
		{"a part of the path, case-insensitive", "README", "docs/readme.md", true},
		{"a part that is not there", "zzz", "docs/readme.md", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			match, err := FileMatcher(tc.pattern)
			require.NoError(t, err)
			assert.Equal(t, tc.want, match(tc.rel))
		})
	}
	t.Run("an empty pattern is an error", func(t *testing.T) {
		_, err := FileMatcher("   ")
		assert.ErrorContains(t, err, "needs a name")
	})
	t.Run("a broken glob is an error that names it", func(t *testing.T) {
		_, err := FileMatcher("[abc")
		assert.ErrorContains(t, err, `not a valid glob "[abc"`)
	})
}

func TestGlobRegexp(t *testing.T) {
	tests := []struct {
		name, glob, s string
		want          bool
	}{
		{"star stays in its folder", "a/*.go", "a/b/c.go", false},
		{"star matches within a folder", "a/*.go", "a/c.go", true},
		{"double star crosses folders", "a/**.go", "a/b/c.go", true},
		{"double star slash matches no folder", "**/c.go", "c.go", true},
		{"question mark is one character", "?.go", "ab.go", false},
		{"question mark does not match a slash", "a?b", "a/b", false},
		{"a class matches one of its characters", "[ab].go", "b.go", true},
		{"other characters are literal", "a.go", "abgo", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			re, err := globRegexp(tc.glob)
			require.NoError(t, err)
			assert.Equal(t, tc.want, re.MatchString(tc.s))
		})
	}
	t.Run("an open class is an error", func(t *testing.T) {
		_, err := globRegexp("[ab")
		assert.ErrorContains(t, err, "[ without ]")
	})
}
