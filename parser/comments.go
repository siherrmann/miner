package parser

// Comment is one comment in a source text, as the language's grammar reads it:
// the lexer already skips comments (CommentLine and CommentBlock rules) and
// knows a string literal from a comment, so a "//" inside a string is not one.
type Comment struct {
	// Start and End are byte offsets into the text: Start is the first byte of
	// the comment marker and End is just past the last byte of the comment (for
	// a line comment, before the line break).
	Start, End int
	// StartLine and EndLine are the 1-based lines the comment starts and ends on.
	StartLine, EndLine int
	// Block is true for a delimited comment (/* ... */), false for a line comment.
	Block bool
}

// Comments lists the comments of text, in order, for a file with the extension
// ext (".go"). The text is read as it is, without the indentation markers the
// parser adds for languages such as Python, so the offsets are into text itself.
func (e *Engine) Comments(text, ext string) ([]Comment, error) {
	rules, ok := e.Grammars[ext]
	if !ok {
		return nil, ErrUnsupportedExtension(ext)
	}
	if ignoresLexerProblems(rules) {
		return nil, ErrCommentsUnreadable(ext)
	}
	return NewLexer(text, rules).comments, nil
}

// ignoresLexerProblems reports whether the grammar says the lexer is not reading
// code in this language (`Config = IgnoreLexerProblems`): a templ file's HTML
// text is full of "//" in URLs, and none of it is a comment.
func ignoresLexerProblems(rules map[string][]*Rule) bool {
	for _, c := range rules["Config"] {
		if len(c.Sequence) > 0 && c.Sequence[0].Target == "IgnoreLexerProblems" {
			return true
		}
	}
	return false
}

// ErrUnsupportedExtension is returned for a file no grammar claims; its value
// is the extension.
type ErrUnsupportedExtension string

// Error names the extension no grammar claims.
func (e ErrUnsupportedExtension) Error() string { return "no grammar for " + string(e) + " files" }

// ErrCommentsUnreadable is returned for a language whose text mixes code with
// something the lexer cannot tell comments from.
type ErrCommentsUnreadable string

// Error names the extension and why its comments cannot be listed.
func (e ErrCommentsUnreadable) Error() string {
	return string(e) + " files mix code with other text, so their comments cannot be told apart reliably"
}

// CommentStyle is how a language writes comments, read from the grammar's
// own CommentLine / CommentBlock rules for the file extension ext (".go").
// line is the line-comment prefix ("//", "#"), "" if the language has none;
// blockStart/blockEnd the block-comment delimiters, "" if none. ok is false
// for an extension no grammar claims.
//
// This is what lets a descriptor be written back into source as a doc
// comment for every language with a grammar, instead of a per-language
// switch somewhere else that has to be kept in step with them.
func (e *Engine) CommentStyle(ext string) (line, blockStart, blockEnd string, ok bool) {
	rules, found := e.Grammars[ext]
	if !found {
		return "", "", "", false
	}
	for _, r := range rules["CommentLine"] {
		prefix := ""
		for _, step := range r.Sequence {
			prefix += step.Target
		}
		if prefix != "" {
			line = prefix
			break
		}
	}
	for _, r := range rules["CommentBlock"] {
		if len(r.Sequence) >= 2 {
			blockStart, blockEnd = r.Sequence[0].Target, r.Sequence[1].Target
			break
		}
	}
	return line, blockStart, blockEnd, true
}
