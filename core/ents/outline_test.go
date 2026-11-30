package ents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/parser"
)

// mdText is a small Markdown document: a top heading, a sub heading, a paragraph under each.
const mdText = "# Top\n\nintro paragraph with enough letters to be an atom.\n\n## Sub\n\nsecond paragraph also long enough for an atom here.\n"

// newEngine returns the parser engine with the built-in grammars.
func newEngine(t testing.TB) *parser.Engine {
	t.Helper()
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	return eng
}

func TestLineEnd(t *testing.T) {
	text := "one\ntwo\nthree"
	cases := []struct {
		name       string
		from, want int
	}{
		{"the end of the first line", 0, 3},
		{"from inside a line", 5, 7},
		{"the last line ends with the text", 9, len(text)},
		{"from the line break itself", 3, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, lineEnd(text, c.from))
		})
	}
}

func TestAtomAt(t *testing.T) {
	atoms := []Atom{{Start: 0, End: 10}, {Start: 20, End: 30}}
	cases := []struct {
		name             string
		off, limit, want int
	}{
		{"the atom holding the offset", 5, 6, 0},
		{"the first atom starting inside the range", 12, 25, 1},
		{"no atom in a gap", 12, 18, -1},
		{"no atom past the last", 30, 40, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, atomAt(atoms, c.off, c.limit))
		})
	}
	t.Run("no atoms", func(t *testing.T) {
		assert.Equal(t, -1, atomAt(nil, 0, 10))
	})
}

func TestFromOutline(t *testing.T) {
	g := newEngine(t).OutlineOrPlain("a.md")
	d := FromOutline(g, mdText, g.ParseOutline(mdText))

	t.Run("every heading is a section entity keyed by its title path", func(t *testing.T) {
		require.Len(t, d.Grammar, 2)
		assert.Equal(t, "sec:top", d.Grammar[0].Key)
		assert.Equal(t, "sec:top > sub", d.Grammar[1].Key)
		assert.Equal(t, "# Top", mdText[d.Grammar[0].Start:d.Grammar[0].End], "the mention is the heading line")
		assert.Equal(t, catalog.OriginGrammar, d.Grammar[0].Origin)
	})
	t.Run("a heading mention belongs to the first atom of its section", func(t *testing.T) {
		assert.Equal(t, 0, d.Grammar[0].Atom)
		assert.Equal(t, 1, d.Grammar[1].Atom)
		assert.Equal(t, d.Atoms[1].Window, d.Grammar[1].Window)
	})
	t.Run("the heading hierarchy is the containment edges", func(t *testing.T) {
		require.Len(t, d.Edges, 2)
		assert.Equal(t, catalog.Edge{Typ: catalog.EdgeContains, Src: "", Dst: "sec:top", Start: 0, End: len(mdText)}, d.Edges[0])
		assert.Equal(t, "sec:top", d.Edges[1].Src)
		assert.Equal(t, "sec:top > sub", d.Edges[1].Dst)
	})
	t.Run("the paragraphs are the atoms", func(t *testing.T) {
		require.Len(t, d.Atoms, 2)
		assert.Equal(t, "intro paragraph with enough letters to be an atom.", d.Atoms[0].View)
	})
	t.Run("a heading without a title has no entity", func(t *testing.T) {
		text := "# !!\n\nsome paragraph with enough letters in it.\n"
		d := FromOutline(g, text, g.ParseOutline(text))
		assert.Empty(t, d.Grammar)
		assert.Empty(t, d.Edges)
	})
}

func TestSortMentions(t *testing.T) {
	t.Run("orders by start, then key, and keeps equal ones in place", func(t *testing.T) {
		ms := []catalog.Mention{{Start: 5, Key: "b"}, {Start: 1, Key: "z"}, {Start: 5, Key: "a"}, {Start: 1, Key: "z", Raw: "second"}}
		sortMentions(ms)
		assert.Equal(t, []catalog.Mention{{Start: 1, Key: "z"}, {Start: 1, Key: "z", Raw: "second"}, {Start: 5, Key: "a"}, {Start: 5, Key: "b"}}, ms)
	})
}
