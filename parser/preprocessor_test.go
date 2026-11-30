package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreprocess(t *testing.T) {
	py := parseGrammarText("Config = IndentationBased\n")

	t.Run("non indentation based is unchanged", func(t *testing.T) {
		src := "func f() {\n\tx\n}\n"
		assert.Equal(t, src, Preprocess(src, parseGrammarText("Extensions = \".go\"\n")))
	})
	t.Run("nil rules", func(t *testing.T) {
		assert.Equal(t, "a\n  b\n", Preprocess("a\n  b\n", nil))
	})
	t.Run("indent and dedent inject braces", func(t *testing.T) {
		got := Preprocess("def f():\n    pass\nx = 1\n", py)
		assert.Equal(t, "def f():\n{     pass\n} \nx = 1\n\n", got)
	})
	t.Run("open blocks are closed at the end", func(t *testing.T) {
		got := Preprocess("def f():\n    pass", py)
		assert.Equal(t, "def f():\n{     pass\n} \n", got)
	})
	t.Run("nested blocks close one by one", func(t *testing.T) {
		got := Preprocess("a:\n  b:\n    c\nd\n", py)
		assert.Equal(t, "a:\n{   b:\n{     c\n} \n} \nd\n\n", got)
	})
	t.Run("blank lines and comments do not affect indentation", func(t *testing.T) {
		got := Preprocess("a:\n    b\n\n# note\n    c\n", py)
		assert.Equal(t, "a:\n{     b\n\n# note\n    c\n\n} \n", got)
	})
	t.Run("tab counts as four spaces", func(t *testing.T) {
		got := Preprocess("a:\n\tb\n", py)
		assert.Equal(t, "a:\n{ \tb\n\n} \n", got)
	})
	t.Run("empty text", func(t *testing.T) {
		assert.Equal(t, "\n", Preprocess("", py))
	})
	t.Run("a Config rule that is not indentation based", func(t *testing.T) {
		assert.Equal(t, "a\n  b\n", Preprocess("a\n  b\n", parseGrammarText("Config = Other\n")))
	})
}

func FuzzPreprocess(f *testing.F) {
	for _, seed := range []string{"def f():\n    pass\nx = 1\n", "a:\n  b:\n    c\nd\n", "a:\n    b\n\n# note\n    c\n", "a:\n\tb\n", ""} {
		f.Add(seed)
	}
	py := parseGrammarText("Config = IndentationBased\n")
	f.Fuzz(func(t *testing.T, text string) {
		got := Preprocess(text, py)
		lines := strings.Count(text, "\n") + 1
		// Every line gains at most "{ " and a closing "} \n" per level it opened.
		require.LessOrEqual(t, len(got), len(text)+1+5*lines)
		require.GreaterOrEqual(t, strings.Count(got, "\n"), lines)
	})
}
