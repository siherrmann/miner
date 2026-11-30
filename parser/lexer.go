package parser

import (
	"strings"
	"text/scanner"
)

// Token is one token of the source text; Type is the text/scanner class.
type Token struct {
	Type             rune
	Value            string
	Line             int // the line the token ends on
	StartLine        int // the line the token starts on -- equal to Line except for a multi-line literal (a Python-style triple-quoted docstring)
	Column           int // 1-based column the token starts at
	CommentStartLine int // first line of the comment run just before the token, 0 if none
	CommentEndLine   int // last line of that comment run, 0 if none
}

// Lexer is a token stream over tokens scanned in advance, so the grammar engine
// can look ahead and backtrack by setting a position.
type Lexer struct {
	tokens   []Token
	problems []Problem
	comments []Comment
	pos      int
}

// BLOCK_START and BLOCK_END are the token values the lexer gives "{" and "}",
// and the names grammars use for them.
const (
	BLOCK_START = "BLOCK_START"
	BLOCK_END   = "BLOCK_END"
)

// quoteRune is the quote character a grammar's Strings or TripleQuote rule
// names ("Single", "Double"); ok is false for any other name.
func quoteRune(name string) (rune, bool) {
	switch name {
	case "Single":
		return 0x27, true
	case "Double":
		return 0x22, true
	default:
		return 0, false
	}
}

// customQuoteChars is the set of quote characters a language's grammar (its
// Strings rule) says delimit a string, so NewLexer scans them itself instead of
// handing them to text/scanner, whose split of single and double quotes is Go's
// convention (a single quote holds exactly one character) and not every
// language's (JS and Python use both for strings of any length). A grammar
// without a Strings rule gets none.
func customQuoteChars(rules map[string][]*Rule) map[rune]bool {
	set := make(map[rune]bool)
	for _, rule := range rules["Strings"] {
		for _, step := range rule.Sequence {
			if r, ok := quoteRune(step.Target); ok {
				set[r] = true
			}
		}
	}
	return set
}

// customTripleChars is the subset of a language's custom quote characters that
// also open and close a multi-line block string (a Python docstring) when three
// appear in a row, from its TripleQuote rule.
func customTripleChars(rules map[string][]*Rule) map[rune]bool {
	set := make(map[rune]bool)
	for _, rule := range rules["TripleQuote"] {
		for _, step := range rule.Sequence {
			if r, ok := quoteRune(step.Target); ok {
				set[r] = true
			}
		}
	}
	return set
}

// scanCustomString scans the string literal opened by the quote q that s stands
// on, with its quotes, and returns it with the line it starts on. With
// allowTriple three quotes open a block string that only three quotes close and
// that may span lines; a one-line string ends at its closing quote, at a line
// break or at the end of the text.
func scanCustomString(s *scanner.Scanner, q rune, allowTriple bool) (text string, startLine int) {
	startLine = s.Pos().Line
	var buf strings.Builder
	buf.WriteRune(s.Next()) // consume the opening quote

	closeCount := 1
	if allowTriple && s.Peek() == q {
		buf.WriteRune(s.Next())
		if s.Peek() == q {
			buf.WriteRune(s.Next())
			closeCount = 3
		} else {
			return buf.String(), startLine // exactly 2 quotes: an empty one-line string
		}
	}

	matched := 0
	for {
		r := s.Next()
		if r == scanner.EOF {
			break
		}
		buf.WriteRune(r)
		if r == 0x5C && closeCount == 1 {
			if nr := s.Next(); nr != scanner.EOF {
				buf.WriteRune(nr)
			}
			matched = 0
			continue
		}
		if r == q {
			matched++
			if matched == closeCount {
				break
			}
			continue
		}
		matched = 0
		if closeCount == 1 && r == '\n' {
			break // unterminated one-line string; stop like text/scanner does
		}
	}
	return buf.String(), startLine
}

// isLexerSpace reports whether r is white space between tokens.
func isLexerSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// NewLexer scans all of input into tokens with the comment and string rules of
// the grammar rules (nil for none). Comments are not tokens: they are kept as
// Comments, and each token records the lines of the comment run just before it.
func NewLexer(input string, rules map[string][]*Rule) *Lexer {
	var s scanner.Scanner
	s.Init(strings.NewReader(input))
	var problems []Problem
	// text/scanner reports a malformed literal by printing to stderr unless it is
	// given somewhere else to put it; keep it, with where it was, for the caller.
	s.Error = func(sc *scanner.Scanner, msg string) {
		pos := sc.Position
		if !pos.IsValid() {
			pos = sc.Pos()
		}
		problems = append(problems, Problem{Line: pos.Line, Column: pos.Column, Message: msg})
	}
	s.Mode = scanner.ScanIdents | scanner.ScanStrings | scanner.ScanRawStrings | scanner.ScanChars | scanner.ScanInts | scanner.ScanFloats

	quoteChars := customQuoteChars(rules)
	tripleChars := customTripleChars(rules)

	var linePrefixes []string
	var blockPrefixes []struct{ start, end string }
	if rules != nil {
		for _, r := range rules["CommentLine"] {
			prefix := ""
			for _, step := range r.Sequence {
				prefix += step.Target
			}
			linePrefixes = append(linePrefixes, prefix)
		}
		for _, r := range rules["CommentBlock"] {
			if len(r.Sequence) >= 2 {
				start := r.Sequence[0].Target
				end := r.Sequence[1].Target
				blockPrefixes = append(blockPrefixes, struct{ start, end string }{start, end})
			}
		}
	}

	var tokens []Token
	var comments []Comment
	var lastCommentStart, lastCommentEnd int

	for {
		for isLexerSpace(s.Peek()) {
			s.Next()
		}

		var tok rune
		var val string
		var tokStartLine int
		var tokStart scanner.Position
		tokCol := s.Pos().Column

		if p := s.Peek(); p != scanner.EOF && quoteChars[p] {
			val, tokStartLine = scanCustomString(&s, p, tripleChars[p])
			tok = scanner.String
		} else {
			tok = s.Scan()
			if tok == scanner.EOF {
				break
			}
			val = s.TokenText()
			tokStartLine = s.Pos().Line
			tokStart = s.Position
			tokCol = tokStart.Column
		}

		isComment := false
		isBlockComment := false
		var blockEnd string

		for _, prefix := range linePrefixes {
			if len(prefix) == 1 && val == prefix {
				isComment = true
				break
			} else if len(prefix) == 2 && val == string(prefix[0]) && s.Peek() == rune(prefix[1]) {
				s.Next()
				isComment = true
				break
			}
		}
		if !isComment {
			for _, bp := range blockPrefixes {
				if len(bp.start) == 1 && val == bp.start {
					isBlockComment = true
					blockEnd = bp.end
					break
				} else if len(bp.start) == 2 && val == string(bp.start[0]) && s.Peek() == rune(bp.start[1]) {
					s.Next()
					isBlockComment = true
					blockEnd = bp.end
					break
				}
			}
		}

		if isComment {
			if lastCommentStart == 0 {
				lastCommentStart = s.Pos().Line
			}
			for p := s.Peek(); p != '\n' && p != scanner.EOF; p = s.Peek() {
				s.Next()
			}
			lastCommentEnd = s.Pos().Line
			comments = append(comments, Comment{Start: tokStart.Offset, End: s.Pos().Offset, StartLine: tokStart.Line, EndLine: s.Pos().Line})
			continue
		}

		if isBlockComment {
			if lastCommentStart == 0 {
				lastCommentStart = s.Pos().Line
			}
			var buf strings.Builder
			for p := s.Peek(); p != scanner.EOF; p = s.Peek() {
				s.Next()
				buf.WriteRune(p)
				if strings.HasSuffix(buf.String(), blockEnd) {
					break
				}
			}
			lastCommentEnd = s.Pos().Line
			comments = append(comments, Comment{Start: tokStart.Offset, End: s.Pos().Offset, StartLine: tokStart.Line, EndLine: s.Pos().Line, Block: true})
			continue
		}

		if val == "{" {
			val = BLOCK_START
		} else if val == "}" {
			val = BLOCK_END
		}

		tokens = append(tokens, Token{
			Type:             tok,
			Value:            val,
			Line:             s.Pos().Line,
			StartLine:        tokStartLine,
			Column:           tokCol,
			CommentStartLine: lastCommentStart,
			CommentEndLine:   lastCommentEnd,
		})

		lastCommentStart = 0
		lastCommentEnd = 0
	}
	tokens = append(tokens, Token{Type: scanner.EOF, Value: "", Line: s.Pos().Line, StartLine: s.Pos().Line, Column: s.Pos().Column})

	return &Lexer{tokens: tokens, pos: 0, problems: problems, comments: comments}
}

// Next consumes and returns the next token.
func (l *Lexer) Next() Token {
	if l.pos >= len(l.tokens) {
		return l.tokens[len(l.tokens)-1]
	}
	tok := l.tokens[l.pos]
	l.pos++
	return tok
}

// Peek looks at the next token without consuming it.
func (l *Lexer) Peek() Token {
	if l.pos >= len(l.tokens) {
		return l.tokens[len(l.tokens)-1]
	}
	return l.tokens[l.pos]
}

// Position returns the current index in the token stream.
func (l *Lexer) Position() int {
	return l.pos
}

// Line returns the current line number in the source file.
func (l *Lexer) Line() int {
	if l.pos >= len(l.tokens) {
		return l.tokens[len(l.tokens)-1].Line
	}
	return l.tokens[l.pos].Line
}

// FirstOnLine reports whether the next token is the first of its line: a
// struct field starts a line, so a field rule tried mid-line (on the element
// type of a []T, after a *) would pair two tokens of different fields.
func (l *Lexer) FirstOnLine() bool {
	if l.pos <= 0 || l.pos >= len(l.tokens) {
		return true
	}
	return l.tokens[l.pos].StartLine != l.tokens[l.pos-1].Line
}

// SetPosition allows backtracking to a previous state.
func (l *Lexer) SetPosition(pos int) {
	l.pos = pos
}

// Problem is something the lexer could not make sense of in the text it was
// given: an unterminated string, a malformed character literal. Line and Column
// are 1-based positions in that text.
type Problem struct {
	Line, Column int
	Message      string
}

// Problems are the malformed spots the lexer met while scanning.
func (l *Lexer) Problems() []Problem { return l.problems }
