package parser

import (
	"strings"
	"testing"
	"text/scanner"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuoteRune(t *testing.T) {
	t.Run("single is the apostrophe", func(t *testing.T) {
		r, ok := quoteRune("Single")
		assert.True(t, ok)
		assert.Equal(t, '\'', r)
	})
	t.Run("double is the quotation mark", func(t *testing.T) {
		r, ok := quoteRune("Double")
		assert.True(t, ok)
		assert.Equal(t, '"', r)
	})
	t.Run("other names are no quote", func(t *testing.T) {
		r, ok := quoteRune("Backtick")
		assert.False(t, ok)
		assert.Equal(t, rune(0), r)
	})
}

func TestCustomQuoteChars(t *testing.T) {
	t.Run("from Strings rule", func(t *testing.T) {
		got := customQuoteChars(parseGrammarText("Strings = \"Single\" \"Double\"\n"))
		assert.Equal(t, map[rune]bool{'\'': true, '"': true}, got)
	})
	t.Run("unknown names are ignored", func(t *testing.T) {
		assert.Empty(t, customQuoteChars(parseGrammarText("Strings = \"Weird\"\n")))
	})
	t.Run("no Strings rule", func(t *testing.T) {
		assert.Empty(t, customQuoteChars(map[string][]*Rule{}))
		assert.Empty(t, customQuoteChars(nil))
	})
}

func TestCustomTripleChars(t *testing.T) {
	t.Run("from TripleQuote rule", func(t *testing.T) {
		assert.Equal(t, map[rune]bool{'"': true}, customTripleChars(parseGrammarText("TripleQuote = \"Double\"\n")))
	})
	t.Run("none", func(t *testing.T) {
		assert.Empty(t, customTripleChars(nil))
	})
}

func TestScanCustomString(t *testing.T) {
	scan := func(src string, triple bool) (string, int, string) {
		var s scanner.Scanner
		s.Init(strings.NewReader(src))
		text, line := scanCustomString(&s, rune(src[0]), triple)
		rest := ""
		for r := s.Next(); r != scanner.EOF; r = s.Next() {
			rest += string(r)
		}
		return text, line, rest
	}

	t.Run("simple string", func(t *testing.T) {
		text, line, rest := scan("\"abc\" tail", false)
		assert.Equal(t, "\"abc\"", text)
		assert.Equal(t, 1, line)
		assert.Equal(t, " tail", rest)
	})
	t.Run("escaped quote", func(t *testing.T) {
		text, _, _ := scan(`"a\"b" x`, false)
		assert.Equal(t, `"a\"b"`, text)
	})
	t.Run("unterminated one-line string stops at the newline", func(t *testing.T) {
		text, _, rest := scan("\"abc\nnext", false)
		assert.Equal(t, "\"abc\n", text)
		assert.Equal(t, "next", rest)
	})
	t.Run("unterminated at EOF", func(t *testing.T) {
		text, _, _ := scan("\"abc", false)
		assert.Equal(t, "\"abc", text)
	})
	t.Run("empty string with triple allowed", func(t *testing.T) {
		text, _, rest := scan("\"\" x", true)
		assert.Equal(t, "\"\"", text)
		assert.Equal(t, " x", rest)
	})
	t.Run("triple quoted spans lines", func(t *testing.T) {
		text, line, rest := scan("\"\"\"doc\nmore\"\"\" after", true)
		assert.Equal(t, "\"\"\"doc\nmore\"\"\"", text)
		assert.Equal(t, 1, line)
		assert.Equal(t, " after", rest)
	})
	t.Run("a lone quote inside a triple string does not close it", func(t *testing.T) {
		text, _, _ := scan("\"\"\"a\"b\"\"\"", true)
		assert.Equal(t, "\"\"\"a\"b\"\"\"", text)
	})
	t.Run("single quote strings", func(t *testing.T) {
		text, _, _ := scan("\x27hello world\x27", false)
		assert.Equal(t, "\x27hello world\x27", text)
	})
	t.Run("backslash at EOF", func(t *testing.T) {
		text, _, _ := scan("\"a\\", false)
		assert.Equal(t, "\"a\\", text)
	})
}

func TestIsLexerSpace(t *testing.T) {
	t.Run("blanks and line breaks are space", func(t *testing.T) {
		for _, r := range []rune{' ', '\t', '\n', '\r'} {
			assert.True(t, isLexerSpace(r), "%q", r)
		}
	})
	t.Run("other runes are not", func(t *testing.T) {
		for _, r := range []rune{'a', '0', 0, '\v', scanner.EOF} {
			assert.False(t, isLexerSpace(r), "%q", r)
		}
	})
}

func TestNewLexer(t *testing.T) {
	goRules := parseGrammarText("CommentLine = \"//\"\nCommentBlock = \"/*\" \"*/\"\n")

	values := func(l *Lexer) []string {
		var out []string
		for _, tok := range l.tokens {
			out = append(out, tok.Value)
		}
		return out
	}

	t.Run("tokens end with EOF", func(t *testing.T) {
		l := NewLexer("a b", nil)
		assert.Equal(t, []string{"a", "b", ""}, values(l))
		assert.Equal(t, rune(scanner.EOF), l.tokens[len(l.tokens)-1].Type)
	})
	t.Run("empty input", func(t *testing.T) {
		l := NewLexer("", nil)
		require.Len(t, l.tokens, 1)
		assert.Equal(t, rune(scanner.EOF), l.tokens[0].Type)
	})
	t.Run("braces become block markers", func(t *testing.T) {
		assert.Equal(t, []string{BLOCK_START, BLOCK_END, ""}, values(NewLexer("{ }", nil)))
	})
	t.Run("line comments are skipped and attached to the next token", func(t *testing.T) {
		l := NewLexer("// doc\n// more\nfunc", goRules)
		assert.Equal(t, []string{"func", ""}, values(l))
		assert.Equal(t, 1, l.tokens[0].CommentStartLine)
		assert.Equal(t, 2, l.tokens[0].CommentEndLine)
	})
	t.Run("block comments are skipped", func(t *testing.T) {
		l := NewLexer("/* a\nb */ x", goRules)
		assert.Equal(t, []string{"x", ""}, values(l))
		assert.NotZero(t, l.tokens[0].CommentStartLine)
		require.Len(t, l.comments, 1)
		assert.True(t, l.comments[0].Block)
	})
	t.Run("comment attachment resets after a token", func(t *testing.T) {
		l := NewLexer("// c\na b", goRules)
		assert.NotZero(t, l.tokens[0].CommentStartLine)
		assert.Zero(t, l.tokens[1].CommentStartLine)
	})
	t.Run("no comment rules means slashes are tokens", func(t *testing.T) {
		assert.Equal(t, []string{"/", "/", "x", ""}, values(NewLexer("// x", nil)))
	})
	t.Run("lines and columns", func(t *testing.T) {
		l := NewLexer("a\n  bc", nil)
		assert.Equal(t, 1, l.tokens[0].Line)
		assert.Equal(t, 2, l.tokens[1].Line)
	})
	t.Run("custom strings with single quotes", func(t *testing.T) {
		rules := parseGrammarText("Strings = \"Single\" \"Double\"\n")
		l := NewLexer("x = \x27abc def\x27", rules)
		assert.Equal(t, []string{"x", "=", "\x27abc def\x27", ""}, values(l))
		assert.Equal(t, rune(scanner.String), l.tokens[2].Type)
		assert.Empty(t, l.Problems())
	})
	t.Run("triple quoted docstring records start and end line", func(t *testing.T) {
		rules := parseGrammarText("Strings = \"Single\" \"Double\"\nTripleQuote = \"Double\"\n")
		l := NewLexer("\"\"\"a\nb\"\"\"\nx", rules)
		require.GreaterOrEqual(t, len(l.tokens), 2)
		assert.Equal(t, 1, l.tokens[0].StartLine)
		assert.Equal(t, 2, l.tokens[0].Line)
	})
	t.Run("malformed literal is recorded as a problem", func(t *testing.T) {
		l := NewLexer("c = \x27ab\x27", nil)
		require.NotEmpty(t, l.Problems())
		assert.NotZero(t, l.Problems()[0].Line)
		assert.NotEmpty(t, l.Problems()[0].Message)
	})
	t.Run("comment offsets", func(t *testing.T) {
		src := "x // hi\ny"
		l := NewLexer(src, goRules)
		require.Len(t, l.comments, 1)
		assert.Equal(t, "// hi", src[l.comments[0].Start:l.comments[0].End])
	})
	t.Run("single character line comment prefix", func(t *testing.T) {
		rules := parseGrammarText("CommentLine = \"#\"\n")
		l := NewLexer("a # note\nb", rules)
		assert.Equal(t, []string{"a", "b", ""}, values(l))
	})
	t.Run("unterminated block comment runs to EOF", func(t *testing.T) {
		l := NewLexer("a /* never closed", goRules)
		assert.Equal(t, []string{"a", ""}, values(l))
	})
}

func TestLexer_Next(t *testing.T) {
	t.Run("consumes tokens in order", func(t *testing.T) {
		l := NewLexer("a b", nil)
		assert.Equal(t, "a", l.Next().Value)
		assert.Equal(t, "b", l.Next().Value)
		assert.Equal(t, 2, l.Position())
	})
	t.Run("stays at EOF", func(t *testing.T) {
		l := NewLexer("a", nil)
		l.Next()
		assert.Equal(t, rune(scanner.EOF), l.Next().Type)
		assert.Equal(t, rune(scanner.EOF), l.Next().Type)
		assert.Equal(t, 2, l.Position())
	})
}

func TestLexer_Peek(t *testing.T) {
	t.Run("does not consume", func(t *testing.T) {
		l := NewLexer("a", nil)
		assert.Equal(t, "a", l.Peek().Value)
		assert.Equal(t, "a", l.Peek().Value)
		assert.Equal(t, 0, l.Position())
	})
	t.Run("reads EOF at the end", func(t *testing.T) {
		l := NewLexer("a", nil)
		l.Next()
		l.Next()
		assert.Equal(t, rune(scanner.EOF), l.Peek().Type)
	})
	t.Run("reads EOF past the end", func(t *testing.T) {
		l := NewLexer("a", nil)
		l.SetPosition(99)
		assert.Equal(t, rune(scanner.EOF), l.Peek().Type)
	})
}

func TestLexer_Position(t *testing.T) {
	t.Run("starts at zero", func(t *testing.T) {
		assert.Equal(t, 0, NewLexer("a b c", nil).Position())
	})
	t.Run("counts consumed tokens", func(t *testing.T) {
		l := NewLexer("a b c", nil)
		l.Next()
		assert.Equal(t, 1, l.Position())
	})
}

func TestLexer_Line(t *testing.T) {
	t.Run("line of the next token", func(t *testing.T) {
		l := NewLexer("a\nb\n", nil)
		assert.Equal(t, 1, l.Line())
		l.Next()
		assert.Equal(t, 2, l.Line())
	})
	t.Run("past the end reads the EOF line", func(t *testing.T) {
		l := NewLexer("a\nb\n", nil)
		l.SetPosition(50)
		assert.Equal(t, l.tokens[len(l.tokens)-1].Line, l.Line())
	})
}

func TestLexer_FirstOnLine(t *testing.T) {
	t.Run("the first token of the text and of a line", func(t *testing.T) {
		l := NewLexer("a b\nc\n", nil)
		assert.True(t, l.FirstOnLine())
		l.Next()
		assert.False(t, l.FirstOnLine())
		l.Next()
		assert.True(t, l.FirstOnLine())
	})
}

func TestLexer_SetPosition(t *testing.T) {
	t.Run("backtracking replays tokens", func(t *testing.T) {
		l := NewLexer("a b c", nil)
		l.Next()
		l.Next()
		l.SetPosition(0)
		assert.Equal(t, "a", l.Next().Value)
	})
	t.Run("jumps forward", func(t *testing.T) {
		l := NewLexer("a b c", nil)
		l.SetPosition(2)
		assert.Equal(t, "c", l.Peek().Value)
	})
}

func TestLexer_Problems(t *testing.T) {
	t.Run("clean text", func(t *testing.T) {
		assert.Empty(t, NewLexer("a b", nil).Problems())
	})
	t.Run("malformed text", func(t *testing.T) {
		assert.NotEmpty(t, NewLexer("\x27ab\x27", nil).Problems())
	})
}

func FuzzNewLexer(f *testing.F) {
	rules := parseGrammarText("CommentLine = \"//\"\nCommentBlock = \"/*\" \"*/\"\nStrings = \"Single\" \"Double\"\nTripleQuote = \"Double\"\n")
	for _, seed := range []string{"a b", "{ }", "// doc\nfunc", "/* a\nb */ x", "x = 'abc def'", "\"\"\"a\nb\"\"\"\nx", "c = 'ab'", "a /* never closed", "\"a\\"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		for _, r := range []map[string][]*Rule{nil, rules} {
			l := NewLexer(input, r)
			require.NotEmpty(t, l.tokens)
			require.LessOrEqual(t, len(l.tokens), len(input)+1)
			require.Equal(t, rune(scanner.EOF), l.tokens[len(l.tokens)-1].Type)
			for _, c := range l.comments {
				require.True(t, 0 <= c.Start && c.Start <= c.End && c.End <= len(input), "comment [%d,%d) in %d bytes", c.Start, c.End, len(input))
			}
		}
	})
}
