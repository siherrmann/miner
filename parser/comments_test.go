package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func commentTexts(t *testing.T, src, ext string) []string {
	t.Helper()
	eng, err := NewEngine(nil)
	require.NoError(t, err)
	cs, err := eng.Comments(src, ext)
	require.NoError(t, err)
	var out []string
	for _, c := range cs {
		out = append(out, src[c.Start:c.End])
	}
	return out
}

func TestEngine_Comments(t *testing.T) {
	t.Run("go line block and trailing", func(t *testing.T) {
		src := "package p\n\n// Doc line one\n// line two\nfunc f() { /* inline */ x := 1 // trailing\n\t_ = x\n}\n\n/* block\nacross */\nvar y = 2\n"
		got := commentTexts(t, src, ".go")
		want := []string{"// Doc line one", "// line two", "/* inline */", "// trailing", "/* block\nacross */"}
		assert.Equal(t, want, got)
	})

	t.Run("a marker inside a string is not a comment", func(t *testing.T) {
		src := "package p\n\nvar u = \"https://example.com/a\" // real\nvar r = `// raw`\nvar c = '/'\n"
		assert.Equal(t, []string{"// real"}, commentTexts(t, src, ".go"))
	})

	t.Run("offsets are bytes even after non-ASCII", func(t *testing.T) {
		src := "package p\n\nvar s = \"äöü日本\" // after\n"
		assert.Equal(t, []string{"// after"}, commentTexts(t, src, ".go"))
	})

	t.Run("python hash comments", func(t *testing.T) {
		got := commentTexts(t, "x = 1  # note\n# whole\ndef f():\n    pass\n", ".py")
		assert.Equal(t, []string{"# note", "# whole"}, got)
	})

	t.Run("lines and block flag", func(t *testing.T) {
		eng, err := NewEngine(nil)
		require.NoError(t, err)
		cs, err := eng.Comments("// a\n/* b\nc */\n", ".go")
		require.NoError(t, err)
		require.Len(t, cs, 2)
		assert.False(t, cs[0].Block)
		assert.Equal(t, 1, cs[0].StartLine)
		assert.True(t, cs[1].Block)
		assert.Equal(t, 2, cs[1].StartLine)
		assert.Equal(t, 3, cs[1].EndLine)
	})

	t.Run("no comments", func(t *testing.T) {
		assert.Empty(t, commentTexts(t, "package p\n", ".go"))
	})

	t.Run("empty text", func(t *testing.T) {
		assert.Empty(t, commentTexts(t, "", ".go"))
	})

	t.Run("a language that cannot be read", func(t *testing.T) {
		eng, err := NewEngine(nil)
		require.NoError(t, err)
		cs, err := eng.Comments("<a href=\"https://x\">x</a>", ".templ")
		assert.Nil(t, cs)
		var target ErrCommentsUnreadable
		require.ErrorAs(t, err, &target)
		assert.Equal(t, ErrCommentsUnreadable(".templ"), target)
	})

	t.Run("an extension no grammar claims", func(t *testing.T) {
		eng, err := NewEngine(nil)
		require.NoError(t, err)
		cs, err := eng.Comments("x", ".nope")
		assert.Nil(t, cs)
		var target ErrUnsupportedExtension
		require.ErrorAs(t, err, &target)
		assert.Equal(t, ErrUnsupportedExtension(".nope"), target)
	})
}

func TestIgnoresLexerProblems(t *testing.T) {
	t.Run("config says ignore", func(t *testing.T) {
		assert.True(t, ignoresLexerProblems(parseGrammarText("Config = IgnoreLexerProblems\n")))
	})
	t.Run("other config", func(t *testing.T) {
		assert.False(t, ignoresLexerProblems(parseGrammarText("Config = IndentationBased\n")))
	})
	t.Run("no config", func(t *testing.T) {
		assert.False(t, ignoresLexerProblems(map[string][]*Rule{}))
	})
	t.Run("nil rules", func(t *testing.T) {
		assert.False(t, ignoresLexerProblems(nil))
	})
	t.Run("empty config sequence", func(t *testing.T) {
		assert.False(t, ignoresLexerProblems(map[string][]*Rule{"Config": {{Name: "Config"}}}))
	})
	t.Run("templ grammar", func(t *testing.T) {
		eng, err := NewEngine(nil)
		require.NoError(t, err)
		assert.True(t, ignoresLexerProblems(eng.Grammars[".templ"]))
		assert.False(t, ignoresLexerProblems(eng.Grammars[".go"]))
	})
}

func TestErrUnsupportedExtension_Error(t *testing.T) {
	t.Run("names the extension", func(t *testing.T) {
		assert.Equal(t, "no grammar for .xyz files", ErrUnsupportedExtension(".xyz").Error())
	})
	t.Run("empty extension", func(t *testing.T) {
		assert.Equal(t, "no grammar for  files", ErrUnsupportedExtension("").Error())
	})
}

func TestErrCommentsUnreadable_Error(t *testing.T) {
	t.Run("names the extension", func(t *testing.T) {
		assert.Contains(t, ErrCommentsUnreadable(".templ").Error(), ".templ files mix code")
	})
	t.Run("says why", func(t *testing.T) {
		assert.ErrorContains(t, ErrCommentsUnreadable(".x"), "cannot be told apart")
	})
}

func TestEngine_CommentStyle(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	t.Run("go has line and block comments", func(t *testing.T) {
		line, bs, be, ok := eng.CommentStyle(".go")
		assert.True(t, ok)
		assert.Equal(t, "//", line)
		assert.Equal(t, "/*", bs)
		assert.Equal(t, "*/", be)
	})
	t.Run("python has only line comments", func(t *testing.T) {
		line, bs, be, ok := eng.CommentStyle(".py")
		assert.True(t, ok)
		assert.Equal(t, "#", line)
		assert.Empty(t, bs)
		assert.Empty(t, be)
	})
	t.Run("unknown extension", func(t *testing.T) {
		line, bs, be, ok := eng.CommentStyle(".nope")
		assert.False(t, ok)
		assert.Empty(t, line+bs+be)
	})
}

func FuzzEngine_Comments(f *testing.F) {
	eng, err := NewEngine(nil)
	require.NoError(f, err)
	f.Add("package p\n\n// Doc line one\nfunc f() { /* inline */ x := 1 // trailing\n}\n", ".go")
	f.Add("package p\n\nvar u = \"https://example.com/a\" // real\nvar r = `// raw`\n", ".go")
	f.Add("x = 1  # note\n# whole\ndef f():\n    pass\n", ".py")
	f.Add("/* never closed", ".c")
	f.Add("'unterminated // x", ".js")
	f.Fuzz(func(t *testing.T, src, ext string) {
		cs, err := eng.Comments(src, ext)
		if err != nil {
			return
		}
		end := 0
		for _, c := range cs {
			require.True(t, end <= c.Start && c.Start <= c.End && c.End <= len(src), "comment [%d,%d) after %d in %d bytes", c.Start, c.End, end, len(src))
			require.LessOrEqual(t, c.StartLine, c.EndLine)
			end = c.End
		}
	})
}
