package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngine_loadOutlines(t *testing.T) {
	base := "Outline = true\nExtensions = \".x\"\nHeading = `^(=+) (.*)$` level=len(1) title=2\n"
	child := "Outline = true\nExtends = \".x\"\nExtensions = \".y\"\n"

	t.Run("a grammar may come before its base", func(t *testing.T) {
		e := &Engine{Outlines: map[string]*OutlineGrammar{}}
		require.NoError(t, e.loadOutlines([]string{child, base}))
		require.Contains(t, e.Outlines, ".x")
		require.Contains(t, e.Outlines, ".y")
		assert.Equal(t, ".x", e.Outlines[".y"].Extends)
		assert.Same(t, e.Outlines[".x"].Heading, e.Outlines[".y"].Heading)
	})
	t.Run("a base that never comes", func(t *testing.T) {
		e := &Engine{Outlines: map[string]*OutlineGrammar{}}
		assert.ErrorContains(t, e.loadOutlines([]string{child}), "unresolvable Extends")
	})
	t.Run("an invalid grammar", func(t *testing.T) {
		e := &Engine{Outlines: map[string]*OutlineGrammar{}}
		assert.ErrorContains(t, e.loadOutlines([]string{"Outline = true\n"}), "no Heading directive")
	})
	t.Run("nothing to load", func(t *testing.T) {
		e := &Engine{Outlines: map[string]*OutlineGrammar{}}
		require.NoError(t, e.loadOutlines(nil))
		assert.Empty(t, e.Outlines)
	})
}

func TestEngine_OutlineFor(t *testing.T) {
	e, err := NewEngine(nil)
	require.NoError(t, err)
	md, ok := e.OutlineFor("notes/readme.md")
	require.True(t, ok)

	t.Run("markdown", func(t *testing.T) {
		assert.Equal(t, []string{".md", ".txt"}, md.Exts)
	})
	t.Run("a plain text file is read like Markdown", func(t *testing.T) {
		txt, ok := e.OutlineFor("notes/NOTES.txt")
		require.True(t, ok)
		assert.Same(t, md, txt)
	})
	t.Run("there is no statute grammar: a .law.md file is a Markdown file", func(t *testing.T) {
		g, ok := e.OutlineFor("bgb/bgb.law.md")
		require.True(t, ok)
		assert.Same(t, md, g)
	})
	t.Run("a code file has none", func(t *testing.T) {
		_, ok := e.OutlineFor("main.go")
		assert.False(t, ok)
	})
	t.Run("case-insensitive", func(t *testing.T) {
		_, ok := e.OutlineFor("README.MD")
		assert.True(t, ok)
	})
	t.Run("the longest extension wins", func(t *testing.T) {
		law := &OutlineGrammar{Exts: []string{".law.md"}}
		e := &Engine{Outlines: map[string]*OutlineGrammar{".md": md, ".law.md": law}}
		g, ok := e.OutlineFor("bgb.law.md")
		require.True(t, ok)
		assert.Same(t, law, g)
	})
}

func TestEngine_OutlineOrPlain(t *testing.T) {
	e, err := NewEngine(nil)
	require.NoError(t, err)

	t.Run("a file an outline grammar claims", func(t *testing.T) {
		md, ok := e.OutlineFor("a.md")
		require.True(t, ok)
		assert.Same(t, md, e.OutlineOrPlain("a.md"))
	})
	t.Run("any other file is plain text", func(t *testing.T) {
		g := e.OutlineOrPlain("main.go")
		assert.True(t, g.Plain)
		assert.Empty(t, g.ParseOutline("# not a heading\n```\n").Sections)
	})
}
