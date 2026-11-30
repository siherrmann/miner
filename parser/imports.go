package parser

import (
	"fmt"
	"text/scanner"

	"github.com/siherrmann/miner/model"
)

// ParseImports lists the import declarations of text, the content of a file
// with the extension ext. It is a pass of its own over the tokens, apart from
// ParseChunk, because an import is a per-file fact and not part of the node and
// edge graph.
//
// The grammar names the shape to look for (`ImportStyle = go`); a language
// whose grammar has no ImportStyle yields no imports, not an error.
func (e *Engine) ParseImports(text, ext string) ([]model.Import, error) {
	rules, ok := e.Grammars[ext]
	if !ok {
		return nil, fmt.Errorf("unsupported file extension: %w", ErrUnsupportedExtension(ext))
	}

	style := ""
	if styleRules, ok := rules["ImportStyle"]; ok && len(styleRules) > 0 && len(styleRules[0].Sequence) > 0 {
		style = styleRules[0].Sequence[0].Target
	}

	lex := NewLexer(Preprocess(text, rules), rules)
	e.noteProblems(lex, rules)

	switch style {
	case "go":
		return e.parseGoStyleImports(lex, rules), nil
	default:
		return nil, nil
	}
}

// parseGoStyleImports finds Go-shaped import statements: a single
// `import "path"` / `import alias "path"` line, or a `import (...)` block
// grouping several such entries. Both forms are just "import" followed by
// either one ImportEntry or a parenthesized run of them, so one hand-written
// scan (in the same spirit as parseBlockEdges' hand-tracked brace depth --
// the Step-sequence matcher only handles fixed-length sequences, and a
// grouped import block is a repeated one) covers both, driven by each
// grammar's own ImportEntry rule rather than anything Go-specific baked in
// here.
//
// Scanning the whole token stream for the literal "import" keyword, rather
// than only at the top of the file, is deliberately simple and still safe:
// "import" is reserved in every language likely to declare
// `ImportStyle = go`, so it can never appear as an identifier, and string
// contents are already single String tokens, not re-lexed -- there's no
// way for this to fire on anything but a real import statement.
func (e *Engine) parseGoStyleImports(lex *Lexer, rules map[string][]*Rule) []model.Import {
	entryRules := rules["ImportEntry"]
	var imports []model.Import

	for lex.Peek().Type != scanner.EOF {
		tok := lex.Next()
		if tok.Value != "import" {
			continue
		}

		if lex.Peek().Value == "(" {
			lex.Next() // consume "("
			for lex.Peek().Value != ")" && lex.Peek().Type != scanner.EOF {
				line := lex.Line()
				pos := lex.Position()
				if captures, ok := e.matchInnerRule(lex, entryRules); ok {
					imports = append(imports, model.Import{
						Alias: captures["Alias"],
						Path:  captures["Path"],
						Line:  line,
					})
				} else {
					// Nothing in ImportEntry matched this token (a blank
					// line's worth of nothing, a comment, ...) -- advance by
					// exactly one token so a malformed entry can't spin the
					// loop forever without swallowing the rest of the block.
					lex.SetPosition(pos + 1)
				}
			}
			if lex.Peek().Value == ")" {
				lex.Next()
			}
			continue
		}

		line := lex.Line()
		if captures, ok := e.matchInnerRule(lex, entryRules); ok {
			imports = append(imports, model.Import{
				Alias: captures["Alias"],
				Path:  captures["Path"],
				Line:  line,
			})
		}
	}
	return imports
}

// stripQuotes trims the single layer of matching quote characters
// text/scanner leaves on a String token's raw text (scanner.TokenText
// returns the literal source substring, quotes included), so a captured
// import path reads as "fmt" would in code, not `"fmt"` with the marks
// still on it.
func stripQuotes(s string) string {
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if first == last && (first == '"' || first == '\'' || first == '`') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
