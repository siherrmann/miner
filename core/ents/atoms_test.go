package ents

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/parser"
)

// checkAtoms asserts what holds for the atoms of any text: in bounds, in order, numbered, and a view
// of the same length as its bytes without line breaks.
func checkAtoms(t *testing.T, text string, atoms []Atom) {
	t.Helper()
	prev := 0
	for i, a := range atoms {
		require.True(t, a.Start >= prev && a.Start < a.End && a.End <= len(text), "atom %d %d-%d in %d bytes", i, a.Start, a.End, len(text))
		assert.Equal(t, i, a.K)
		assert.Equal(t, AtomWindow(i), a.Window)
		assert.Len(t, a.View, a.End-a.Start)
		assert.NotContains(t, a.View, "\n")
		assert.Equal(t, HashView(a.View), a.Hash)
		assert.LessOrEqual(t, utf8.RuneCountInString(a.View), maxRunes+tinyRunes, "an atom is not bigger than the limit and a tiny rest")
		prev = a.End
	}
}

func TestHashView(t *testing.T) {
	t.Run("is 16 bytes of SHA-256 in hex", func(t *testing.T) {
		assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb924", HashView(""))
	})
	t.Run("differs with the view", func(t *testing.T) {
		assert.NotEqual(t, HashView("a"), HashView("b"))
	})
}

func TestFlatten(t *testing.T) {
	t.Run("line breaks and tabs become spaces", func(t *testing.T) {
		assert.Equal(t, "a  b c", flatten("a\r\nb\tc"))
	})
	t.Run("a flat text is returned as is", func(t *testing.T) {
		assert.Equal(t, "plain", flatten("plain"))
	})
}

func TestViewOf(t *testing.T) {
	t.Run("is the flattened text", func(t *testing.T) {
		assert.Equal(t, "a b", ViewOf("a\nb"))
	})
}

func TestAtomWindow(t *testing.T) {
	t.Run("every atom is its own window", func(t *testing.T) {
		assert.Equal(t, windowBase, AtomWindow(0))
		assert.Equal(t, windowBase+3, AtomWindow(3))
	})
}

func TestAtomizeOutline(t *testing.T) {
	md := newEngine(t).OutlineOrPlain("a.md")

	t.Run("headings are barriers and the paragraphs below are atoms of their section", func(t *testing.T) {
		atoms := atomizeOutline(md, mdText, md.ParseOutline(mdText))
		checkAtoms(t, mdText, atoms)
		require.Len(t, atoms, 2)
		assert.Equal(t, 0, atoms[0].Section)
		assert.Equal(t, 1, atoms[1].Section)
	})
	t.Run("front matter and fenced code are no atoms", func(t *testing.T) {
		text := "---\ntitle: front matter that is long enough\n---\n\nparagraph text that is long enough.\n\n```\nfenced code that is long enough to count\n```\n"
		atoms := atomizeOutline(md, text, md.ParseOutline(text))
		checkAtoms(t, text, atoms)
		require.Len(t, atoms, 1)
		assert.Equal(t, "paragraph text that is long enough.", atoms[0].View)
	})
	t.Run("short paragraphs are packed into one atom", func(t *testing.T) {
		text := "first short paragraph.\n\nsecond short paragraph.\n"
		atoms := atomizeOutline(md, text, md.ParseOutline(text))
		checkAtoms(t, text, atoms)
		require.Len(t, atoms, 1)
		assert.Equal(t, "first short paragraph.  second short paragraph.", atoms[0].View)
	})
	t.Run("a block with too few letters is no atom", func(t *testing.T) {
		text := "# T\n\nshort\n"
		assert.Empty(t, atomizeOutline(md, text, md.ParseOutline(text)))
	})
	t.Run("a file no grammar claims is free text", func(t *testing.T) {
		g := &parser.OutlineGrammar{Plain: true}
		text := "# not a heading\n\n```\nthe axolotl config lives here and is not skipped as a code block\n```\n\n" +
			strings.Repeat("{\"key\": \"value of the setting that goes on\"},\n", 60)
		atoms := atomizeOutline(g, text, g.ParseOutline(text))
		checkAtoms(t, text, atoms)
		var all strings.Builder
		for _, a := range atoms {
			all.WriteString(text[a.Start:a.End])
		}
		assert.Contains(t, all.String(), "axolotl config", "text between ``` is not skipped")
		assert.Contains(t, all.String(), "# not a heading", "a # line is text")
		assert.Greater(t, len(atoms), 3, "a long file without blank lines is cut into several atoms")
	})
}

func FuzzAtomizeOutline(f *testing.F) {
	md := newEngine(f).OutlineOrPlain("a.md")
	plain := &parser.OutlineGrammar{Plain: true}
	f.Add(mdText, false)
	f.Add("---\ntitle: x\n---\n\ntext\n\n```\ncode\n```\n", false)
	f.Add("first short paragraph.\n\nsecond short paragraph.\n", true)
	f.Add(strings.Repeat("ein Satz. ", 200), true)
	f.Add("ä\r\n\tö ü "+strings.Repeat("ß", 900), false)
	f.Fuzz(func(t *testing.T, text string, isPlain bool) {
		g := md
		if isPlain {
			g = plain
		}
		checkAtoms(t, text, atomizeOutline(g, text, g.ParseOutline(text)))
	})
}

func TestPackParas(t *testing.T) {
	text := strings.Repeat("word ", 100) + "\n\n" + strings.Repeat("next ", 100)
	paras := []para{{start: 0, end: 499, sec: 2}, {start: 501, end: len(text), sec: 2}}

	t.Run("paragraphs are packed up to the atom size", func(t *testing.T) {
		atoms := packParas(nil, text, paras)
		require.NotEmpty(t, atoms)
		for _, a := range atoms {
			assert.LessOrEqual(t, utf8.RuneCountInString(a.View), maxRunes+tinyRunes)
			assert.Equal(t, 2, a.Section)
			assert.Equal(t, -1, a.Window, "the window is numbered by the caller")
		}
		assert.Equal(t, 0, atoms[0].Start)
		assert.Equal(t, len(text), atoms[len(atoms)-1].End)
	})
	t.Run("a tiny rest is merged into the next piece even past the atom size", func(t *testing.T) {
		text := "tiny rest " + strings.Repeat("x", maxRunes)
		atoms := packParas(nil, text, []para{{start: 0, end: len(text)}})
		require.Len(t, atoms, 1)
		assert.Equal(t, maxRunes+10, utf8.RuneCountInString(atoms[0].View))
	})
	t.Run("appends to what is there", func(t *testing.T) {
		atoms := packParas([]Atom{{K: 9}}, text, paras[:1])
		assert.Equal(t, 9, atoms[0].K)
		assert.Greater(t, len(atoms), 1)
	})
	t.Run("no paragraphs are no atoms", func(t *testing.T) {
		assert.Empty(t, packParas(nil, text, nil))
	})
}

func TestSplitPieces(t *testing.T) {
	t.Run("a short text is one piece", func(t *testing.T) {
		assert.Equal(t, [][2]int{{0, 5}}, splitPieces("hello", 0, 5, 10))
	})
	t.Run("cuts after a sentence end", func(t *testing.T) {
		text := "One two three. Four five six seven"
		ps := splitPieces(text, 0, len(text), 20)
		require.Len(t, ps, 2)
		assert.Equal(t, "One two three. ", text[ps[0][0]:ps[0][1]])
		assert.Equal(t, "Four five six seven", text[ps[1][0]:ps[1][1]])
	})
	t.Run("cuts at a space without a sentence end", func(t *testing.T) {
		text := "aaaa bbbb cccc dddd"
		ps := splitPieces(text, 0, len(text), 12)
		assert.Equal(t, "aaaa bbbb ", text[ps[0][0]:ps[0][1]])
	})
	t.Run("cuts a word at a rune boundary", func(t *testing.T) {
		text := strings.Repeat("ü", 25)
		ps := splitPieces(text, 0, len(text), 10)
		require.Len(t, ps, 3)
		for _, p := range ps {
			assert.True(t, utf8.ValidString(text[p[0]:p[1]]))
		}
	})
	t.Run("the pieces cover the range in order", func(t *testing.T) {
		text := strings.Repeat("Satz eins. ", 40)
		ps := splitPieces(text, 3, len(text)-2, 50)
		assert.Equal(t, 3, ps[0][0])
		assert.Equal(t, len(text)-2, ps[len(ps)-1][1])
		for i := 1; i < len(ps); i++ {
			assert.GreaterOrEqual(t, ps[i][0], ps[i-1][1])
		}
	})
}
