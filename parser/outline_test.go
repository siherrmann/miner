package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutlineGrammar_ParseOutline(t *testing.T) {
	e, err := NewEngine(nil)
	require.NoError(t, err)
	g, ok := e.OutlineFor("x.md")
	require.True(t, ok)

	t.Run("dynamic depth", func(t *testing.T) {
		d := g.ParseOutline("# A\ntext\n### C skips a level\n## B\n#### D\n# E\n")
		require.Len(t, d.Sections, 5)
		parents := []int{}
		for _, s := range d.Sections {
			parents = append(parents, s.Parent)
		}
		assert.Equal(t, []int{-1, 0, 0, 2, -1}, parents, "C hangs under A although ## is missing; D under B")
		assert.Equal(t, 3, d.Sections[1].Level)
	})

	t.Run("spans partition the text", func(t *testing.T) {
		text := "pre\n# A\nbody a\n## A1\nbody a1\n# B\nbody b\n"
		d := g.ParseOutline(text)
		require.Len(t, d.Sections, 3)
		a, a1, b := d.Sections[0], d.Sections[1], d.Sections[2]
		assert.Equal(t, "# A\nbody a\n## A1\nbody a1\n", text[a.Start:a.End])
		assert.Equal(t, "## A1\nbody a1\n", text[a1.Start:a1.End])
		assert.Equal(t, "# B\nbody b\n", text[b.Start:b.End])
		assert.Equal(t, 2, a.StartLine)
		assert.Equal(t, 5, a.EndLine)
	})

	t.Run("fences and non-headings", func(t *testing.T) {
		d := g.ParseOutline("# Real\n```\n# not a heading\n```\n#hashtag\n####### seven\n")
		assert.Len(t, d.Sections, 1)
	})

	t.Run("front matter is skipped", func(t *testing.T) {
		d := g.ParseOutline("---\nTitle: Foo\n# not a heading\n---\n# Foo\n")
		require.Len(t, d.Sections, 1)
		assert.Equal(t, 5, d.Sections[0].StartLine)
	})

	t.Run("closing hashes and CRLF", func(t *testing.T) {
		d := g.ParseOutline("## Title ##\r\ntext\r\n")
		require.Len(t, d.Sections, 1)
		assert.Equal(t, "Title", d.Sections[0].Title)
	})

	t.Run("a statute is free text with Markdown headings", func(t *testing.T) {
		text := "# Gesetz\n\n##### § 1 Erstes\n\n(1) Siehe § 2 Abs. 1 und 3 sowie § 3.\n(2) Nichts.\n\n##### § 2 Zweites\n\n(1) Text.\n"
		d := g.ParseOutline(text)
		require.Len(t, d.Sections, 3)
		assert.Equal(t, "§ 1 Erstes", d.Sections[1].Title)
		assert.Equal(t, 0, d.Sections[1].Parent)
		assert.Equal(t, "##### § 1 Erstes\n\n(1) Siehe § 2 Abs. 1 und 3 sowie § 3.\n(2) Nichts.\n\n", text[d.Sections[1].Start:d.Sections[1].End], "the paragraph signs and (1) markers are text, not structure")
	})

	t.Run("empty", func(t *testing.T) {
		d := g.ParseOutline("")
		assert.Empty(t, d.Sections)
	})
}

func TestParseOutlineGrammar(t *testing.T) {
	t.Run("minimal", func(t *testing.T) {
		g, err := ParseOutlineGrammar("Outline = true\nExtensions = \".x\"\nHeading = `^(=+) (.*)$` level=len(1) title=2\n", nil)
		require.NoError(t, err)
		d := g.ParseOutline("== a\n=== b\n")
		require.Len(t, d.Sections, 2)
		assert.Equal(t, 2, d.Sections[0].Level)
	})
	t.Run("level as integer group", func(t *testing.T) {
		g, err := ParseOutlineGrammar("Outline = true\nHeading = `^H([1-9]) (.*)$` level=1 title=2\n", nil)
		require.NoError(t, err)
		d := g.ParseOutline("H1 a\nH3 b\n")
		assert.Equal(t, 3, d.Sections[1].Level)
	})
	t.Run("extends", func(t *testing.T) {
		base, err := ParseOutlineGrammar("Outline = true\nExtensions = \".x\"\nHeading = `^(=+) (.*)$` level=len(1) title=2\n", nil)
		require.NoError(t, err)
		g, err := ParseOutlineGrammar("Outline = true\nExtends = \".x\"\nExtensions = \".y\"\n", func(ext string) (*OutlineGrammar, bool) { return base, ext == ".x" })
		require.NoError(t, err)
		assert.Equal(t, []string{".y"}, g.Exts)
		assert.Len(t, g.ParseOutline("= a\n").Sections, 1)
	})
	t.Run("errors", func(t *testing.T) {
		for name, text := range map[string]string{
			"no heading":           "Outline = true\n",
			"bad regex":            "Outline = true\nHeading = `(`\n",
			"unterminated":         "Outline = true\nHeading = `abc\n",
			"unknown":              "Outline = true\nHeading = `x`\nBogus = 1\n",
			"no equals":            "Outline\n",
			"unknown base":         "Outline = true\nExtends = \".nope\"\nHeading = `x`\n",
			"removed rule":         "Outline = true\nHeading = `x`\nIgnore = `todo`\n",
			"removed kind":         "Outline = true\nHeading = `x`\nKind = buch `^Buch`\n",
			"negative title group": "Outline = true\nHeading = `(x)` title=-1\n",
			"negative level group": "Outline = true\nHeading = `(x)` level=len(-1)\n",
			"level not a number":   "Outline = true\nHeading = `(x)` level=one\n",
			"front matter empty":   "Outline = true\nFrontMatter =\nHeading = `x`\n",
		} {
			t.Run(name, func(t *testing.T) {
				_, err := ParseOutlineGrammar(text, func(string) (*OutlineGrammar, bool) { return nil, false })
				assert.Error(t, err)
			})
		}
	})
	t.Run("an unknown base is errUnknownBase", func(t *testing.T) {
		_, err := ParseOutlineGrammar("Outline = true\nExtends = \".nope\"\nHeading = `x`\n", func(string) (*OutlineGrammar, bool) { return nil, false })
		assert.ErrorIs(t, err, errUnknownBase)
	})
	t.Run("a group beyond the expression matches no title", func(t *testing.T) {
		g, err := ParseOutlineGrammar("Outline = true\nHeading = `^(#+) (.*)$` level=len(1) title=9\n", nil)
		require.NoError(t, err)
		d := g.ParseOutline("# a\n")
		require.Len(t, d.Sections, 1)
		assert.Empty(t, d.Sections[0].Title)
	})
}

func TestIsOutline(t *testing.T) {
	t.Run("declares itself an outline grammar", func(t *testing.T) {
		assert.True(t, IsOutline("// c\nOutline = true\n"))
	})
	t.Run("a code grammar", func(t *testing.T) {
		assert.False(t, IsOutline("Extensions = \".go\"\n"))
	})
}

func TestSplitValues(t *testing.T) {
	t.Run("raw and quoted values stay together", func(t *testing.T) {
		got, err := splitValues("a `b c` \"d e\" key=`x y` z")
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "`b c`", "\"d e\"", "key=`x y`", "z"}, got)
	})
	t.Run("escaped quote inside a quoted value", func(t *testing.T) {
		got, err := splitValues(`"a\" b" c`)
		require.NoError(t, err)
		assert.Equal(t, []string{`"a\" b"`, "c"}, got)
	})
	t.Run("unterminated backtick", func(t *testing.T) {
		_, err := splitValues("`open")
		assert.Error(t, err)
	})
	t.Run("unterminated quote", func(t *testing.T) {
		_, err := splitValues(`"open`)
		assert.Error(t, err)
	})
	t.Run("blank text has no values", func(t *testing.T) {
		got, err := splitValues(" \t ")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestUnquote(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"raw", "`a b`", "a b"},
		{"quoted with escape", `"a\tb"`, "a\tb"},
		{"quoted with invalid escape loses only its quotes", `"a\qb"`, `a\qb`},
		{"bare", "abc", "abc"},
		{"lone backtick", "`", "`"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unquote(tc.in))
		})
	}
}

func TestOption(t *testing.T) {
	fields := []string{"`re`", "level=len(1)", "title=`2`"}
	t.Run("unquotes the value", func(t *testing.T) {
		v, ok := option(fields, "title")
		assert.True(t, ok)
		assert.Equal(t, "2", v)
	})
	t.Run("plain value", func(t *testing.T) {
		v, ok := option(fields, "level")
		assert.True(t, ok)
		assert.Equal(t, "len(1)", v)
	})
	t.Run("missing key", func(t *testing.T) {
		v, ok := option(fields, "kind")
		assert.False(t, ok)
		assert.Empty(t, v)
	})
	t.Run("a key is not a prefix of another", func(t *testing.T) {
		_, ok := option([]string{"titles=1"}, "title")
		assert.False(t, ok)
	})
}

func TestOutlineGrammar_inherit(t *testing.T) {
	t.Run("copies the heading and front matter but not the extensions", func(t *testing.T) {
		base, err := ParseOutlineGrammar("Outline = true\nExtensions = \".x\"\nFrontMatter = `^---$`\nHeading = `^H([1-9]) (.*)$` level=1 title=2\n", nil)
		require.NoError(t, err)
		g := &OutlineGrammar{Exts: []string{".y"}}
		g.inherit(base)
		assert.Same(t, base.Heading, g.Heading)
		assert.Same(t, base.FrontMatter, g.FrontMatter)
		assert.Equal(t, 1, g.LevelGroup)
		assert.False(t, g.LevelIsLen)
		assert.Equal(t, 2, g.TitleGroup)
		assert.Equal(t, []string{".y"}, g.Exts)
	})
}

func FuzzParseOutlineGrammar(f *testing.F) {
	for _, seed := range []string{
		"Outline = true\nExtensions = \".x\"\nHeading = `^(=+) (.*)$` level=len(1) title=2\n",
		"Outline = true\nHeading = `^H([1-9]) (.*)$` level=1 title=2\n",
		"Outline = true\nExtends = \".md\"\nExtensions = \".y\"\n",
		"Outline = true\nHeading = `(x)` title=-1\n",
		"Outline = true\nHeading = `abc\n",
	} {
		f.Add(seed, "# a\n## b\ntext\n")
	}
	e, err := NewEngine(nil)
	require.NoError(f, err)
	base := func(ext string) (*OutlineGrammar, bool) {
		g, ok := e.Outlines[ext]
		return g, ok
	}
	f.Fuzz(func(t *testing.T, grammar, doc string) {
		g, err := ParseOutlineGrammar(grammar, base)
		if err != nil {
			return
		}
		checkOutline(t, doc, g.ParseOutline(doc))
	})
}

func FuzzOutlineGrammar_ParseOutline(f *testing.F) {
	for _, seed := range []string{
		"# A\ntext\n### C skips a level\n## B\n#### D\n# E\n",
		"pre\n# A\nbody a\n## A1\nbody a1\n# B\nbody b\n",
		"# Real\n```\n# not a heading\n```\n#hashtag\n####### seven\n",
		"---\nTitle: Foo\n# not a heading\n---\n# Foo\n",
		"## Title ##\r\ntext\r\n",
		"",
	} {
		f.Add(seed)
	}
	e, err := NewEngine(nil)
	require.NoError(f, err)
	md, ok := e.OutlineFor("x.md")
	require.True(f, ok)
	f.Fuzz(func(t *testing.T, doc string) {
		checkOutline(t, doc, md.ParseOutline(doc))
		assert.Empty(t, plainOutline.ParseOutline(doc).Sections)
	})
}

// checkOutline asserts that the sections of d lie inside doc and nest under
// earlier sections.
func checkOutline(t *testing.T, doc string, d *OutlineDoc) {
	t.Helper()
	require.LessOrEqual(t, len(d.Sections), d.Lines)
	for i, s := range d.Sections {
		require.Equal(t, i, s.ID)
		require.True(t, 0 <= s.Start && s.Start <= s.End && s.End <= len(doc), "section [%d,%d) in %d bytes", s.Start, s.End, len(doc))
		require.True(t, s.Parent < i, "parent %d of section %d", s.Parent, i)
	}
}
