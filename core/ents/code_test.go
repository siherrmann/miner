package ents

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
)

// goSrc is a small Go file: an import with alias, a documented function calling another, a directive
// comment and a type.
const goSrc = "package a\n\nimport (\n\tf \"fmt\"\n)\n\n// Alpha greets the whole wide world with a friendly message.\n// It calls Beta.\nfunc Alpha() { Beta(); f.Println() }\n\n//go:noinline\nfunc Beta() {}\n\ntype T struct{ x int }\n"

// edgesOf returns the edges of type typ as "src>dst" pairs.
func edgesOf(d Doc, typ string) []string {
	var out []string
	for _, e := range d.Edges {
		if e.Typ == typ {
			out = append(out, e.Src+">"+e.Dst)
		}
	}
	return out
}

func TestFromCode(t *testing.T) {
	eng := newEngine(t)
	d, err := FromCode(eng, "a.go", goSrc)
	require.NoError(t, err)

	t.Run("the declared symbols are grammar mentions", func(t *testing.T) {
		var keys []string
		for _, m := range d.Grammar {
			keys = append(keys, m.Key)
			assert.Equal(t, -1, m.Window, "symbols have no co-occurrence window")
		}
		assert.Equal(t, []string{"sym:func:Alpha", "sym:func:Beta", "sym:type:T"}, keys)
		assert.Equal(t, "func Alpha() { Beta(); f.Println() }", goSrc[d.Grammar[0].Start:d.Grammar[0].End])
	})
	t.Run("declarations, calls and imports are the exact edges", func(t *testing.T) {
		assert.Equal(t, []string{">Alpha", ">Beta", ">T"}, edgesOf(d, catalog.EdgeDefines))
		assert.Equal(t, []string{"Alpha>Beta", "Alpha>Println"}, edgesOf(d, catalog.EdgeCalls))
		assert.Equal(t, []string{">fmt"}, edgesOf(d, catalog.EdgeImports))
		for _, e := range d.Edges {
			if e.Typ == catalog.EdgeDefines && e.Dst == "Alpha" {
				assert.True(t, strings.HasPrefix(goSrc[e.Start:e.End], "// Alpha greets"), "a declaration starts at its doc comment")
			}
		}
	})
	t.Run("the edges are in file order", func(t *testing.T) {
		for i := 1; i < len(d.Edges); i++ {
			assert.LessOrEqual(t, d.Edges[i-1].Start, d.Edges[i].Start)
		}
	})
	t.Run("the prose comments are the atoms, directives are not", func(t *testing.T) {
		require.Len(t, d.Atoms, 1)
		assert.Equal(t, "   Alpha greets the whole wide world with a friendly message.    It calls Beta.", d.Atoms[0].View)
	})
	t.Run("a small file is one chunk", func(t *testing.T) {
		require.Len(t, d.Chunks, 1)
		assert.Equal(t, catalog.AtomRef{Start: 0, End: len(goSrc), Hash: HashView(flatten(goSrc))}, d.Chunks[0])
	})
	t.Run("a file no grammar claims is an error", func(t *testing.T) {
		_, err := FromCode(eng, "a.unknownext", "x")
		var unsupported parser.ErrUnsupportedExtension
		assert.ErrorAs(t, err, &unsupported)
	})
}

func FuzzFromCode(f *testing.F) {
	eng := newEngine(f)
	f.Add(goSrc)
	f.Add("package b\n\nfunc Gamma() {}\n")
	f.Add("/* unterminated")
	f.Add("func (")
	f.Fuzz(func(t *testing.T, src string) {
		d, err := FromCode(eng, "x.go", src)
		if err != nil {
			return
		}
		checkAtoms(t, src, d.Atoms)
		for _, c := range d.Chunks {
			require.True(t, c.Start >= 0 && c.Start < c.End && c.End <= len(src), "chunk %d-%d in %d bytes", c.Start, c.End, len(src))
		}
		for _, m := range d.Grammar {
			require.True(t, m.Start >= 0 && m.Start <= m.End && m.End <= len(src), "mention %d-%d in %d bytes", m.Start, m.End, len(src))
		}
		for _, e := range d.Edges {
			require.True(t, e.Start >= 0 && e.Start <= e.End && e.End <= len(src), "edge %d-%d in %d bytes", e.Start, e.End, len(src))
		}
	})
}

func TestCodeChunks(t *testing.T) {
	long := func(name string) string {
		return "func " + name + "() {\n" + strings.Repeat("\tx := compute(something, else, entirely)\n", 12) + "}\n"
	}
	text := "package p\n\n" + long("A") + "\n" + long("B")
	starts := lineStarts(text)
	lineOf := func(off int) int { return strings.Count(text[:off], "\n") + 1 }
	a := strings.Index(text, "func A")
	b := strings.Index(text, "func B")
	top := []*model.Node{
		{Name: "B", Line: lineOf(b), EndLine: lineOf(len(text) - 2)},
		{Name: "A", Line: lineOf(a), EndLine: lineOf(b - 3)},
	}

	t.Run("every declaration starts a chunk, in file order", func(t *testing.T) {
		cs := codeChunks(text, top, starts)
		var begins []int
		for _, c := range cs {
			begins = append(begins, c.Start)
			assert.Equal(t, HashView(flatten(text[c.Start:c.End])), c.Hash)
		}
		assert.Contains(t, begins, b)
		assert.Equal(t, len(text), cs[len(cs)-1].End)
	})
	t.Run("the text between declarations is a chunk too when it has letters", func(t *testing.T) {
		cs := codeChunks(text, top, starts)
		assert.Equal(t, 0, cs[0].Start, "the package clause is joined with the first declaration")
	})
	t.Run("a nested declaration adds nothing", func(t *testing.T) {
		nested := append([]*model.Node{{Name: "inner", Line: lineOf(a) + 1, EndLine: lineOf(a) + 2}}, top...)
		assert.Equal(t, codeChunks(text, top, starts), codeChunks(text, nested, starts))
	})
	t.Run("a file without letters has no chunks", func(t *testing.T) {
		assert.Empty(t, codeChunks("{}\n", nil, lineStarts("{}\n")))
	})
}

func TestSplitLines(t *testing.T) {
	t.Run("cuts at line ends into pieces of at most max runes", func(t *testing.T) {
		text := "aaaa\nbbbb\ncccc\n"
		assert.Equal(t, [][2]int{{0, 10}, {10, 15}}, splitLines(text, 0, len(text), 10))
	})
	t.Run("a line longer than max is cut inside", func(t *testing.T) {
		text := "short\n" + strings.Repeat("word ", 10) + "\nend"
		ps := splitLines(text, 0, len(text), 12)
		for _, p := range ps {
			assert.LessOrEqual(t, utf8.RuneCountInString(text[p[0]:p[1]]), 12)
		}
		assert.Equal(t, 0, ps[0][0])
		assert.Equal(t, len(text), ps[len(ps)-1][1])
	})
	t.Run("an empty range is no piece", func(t *testing.T) {
		assert.Empty(t, splitLines("abc", 1, 1, 10))
	})
}

func TestLineStarts(t *testing.T) {
	t.Run("every line starts after a line break", func(t *testing.T) {
		assert.Equal(t, []int{0, 2, 3}, lineStarts("a\n\nb"))
	})
	t.Run("a trailing line break starts an empty line", func(t *testing.T) {
		assert.Equal(t, []int{0, 2}, lineStarts("a\n"))
	})
	t.Run("an empty text is one line", func(t *testing.T) {
		assert.Equal(t, []int{0}, lineStarts(""))
	})
}

func TestLineOffset(t *testing.T) {
	text := "ab\ncd\n"
	starts := lineStarts(text)
	cases := []struct {
		name       string
		line, want int
	}{
		{"the first line starts at 0", 1, 0},
		{"the second line", 2, 3},
		{"a line before the first is 0", 0, 0},
		{"a line after the last is the end", 9, len(text)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, lineOffset(text, starts, c.line))
		})
	}
}

func TestCommentAtoms(t *testing.T) {
	text := "// first line of a comment that has words\n// and its second line\n\n\n// a separate comment block with words\nx := 1 // nolint\n//go:generate stringer -type=Kind\n"
	cs := func() []parser.Comment {
		var out []parser.Comment
		for off := 0; ; {
			i := strings.Index(text[off:], "//")
			if i < 0 {
				return out
			}
			s := off + i
			e := lineEnd(text, s)
			out = append(out, parser.Comment{Start: s, End: e})
			off = e
		}
	}()

	t.Run("adjacent comments are one block, a blank line separates blocks", func(t *testing.T) {
		atoms := commentAtoms(text, cs, "//", "/*", "*/")
		checkAtoms(t, text, atoms)
		require.Len(t, atoms, 2)
		assert.Equal(t, "   first line of a comment that has words    and its second line", atoms[0].View)
		assert.Equal(t, "   a separate comment block with words", atoms[1].View)
	})
	t.Run("directives and short comments are no atoms", func(t *testing.T) {
		atoms := commentAtoms(text, cs, "//", "/*", "*/")
		for _, a := range atoms {
			assert.NotContains(t, a.View, "go:generate")
			assert.NotContains(t, a.View, "nolint")
		}
	})
	t.Run("no comments are no atoms", func(t *testing.T) {
		assert.Empty(t, commentAtoms(text, nil, "//", "/*", "*/"))
	})
}

func TestLetters(t *testing.T) {
	t.Run("counts what is not blank", func(t *testing.T) {
		assert.Equal(t, 4, letters(" a\tb\n{ü"))
	})
	t.Run("blanks only is zero", func(t *testing.T) {
		assert.Equal(t, 0, letters(" \t\r\n"))
	})
}

func TestOnlyBlankBetween(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"nothing between", "", true},
		{"one line break", " \n\t", true},
		{"two line breaks separate", "\n\n", false},
		{"code separates", " x ", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, onlyBlankBetween(c.in))
		})
	}
}

func TestIsDirectiveBlock(t *testing.T) {
	cases := []struct {
		name, c, line string
		want          bool
	}{
		{"a go directive", "//go:generate stringer", "//", true},
		{"a build constraint", "// +build linux", "//", true},
		{"a linter directive", "//nolint:errcheck", "//", true},
		{"prose", "// Alpha does things", "//", false},
		{"a block comment is never a directive", "/* go:generate */", "//", false},
		{"a language without line comments has none", "go:generate", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, isDirectiveBlock(c.c, c.line))
		})
	}
}

func TestMaskComment(t *testing.T) {
	cases := []struct{ name, c, want string }{
		{"line markers are blanked on every line", "// one\n  // two", "   one      two"},
		{"block markers and the leading stars are blanked", "/* one\n * two\n */", "   one    two    "},
		{"a hash comment", "# one", "  one"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line, bs, be := "//", "/*", "*/"
			if strings.HasPrefix(c.c, "#") {
				line, bs, be = "#", "", ""
			}
			got := maskComment(c.c, line, bs, be)
			assert.Equal(t, c.want, got)
			assert.Len(t, got, len(c.c), "the view keeps every offset")
		})
	}
}
