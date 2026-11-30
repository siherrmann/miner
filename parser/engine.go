// Package parser is the grammar engine of the miner: it reads the declarative
// .grammar files (the embedded ones in grammar/ and custom ones a project adds)
// and uses them to cut source text into nodes, call edges, imports and comments
// (the token based code grammars), and documents into sections (the line based
// outline grammars).
package parser

import (
	"embed"
	"fmt"
	"os"
)

//go:embed grammar/*.grammar
var grammarFiles embed.FS

// Engine holds the compiled grammars, keyed by the file extension they handle,
// and collects the lexer problems of what it parses until TakeProblems.
type Engine struct {
	problems []Problem // lexer problems since the last TakeProblems

	// Grammars are the code grammars: rule name to its alternatives, per
	// extension (".go").
	Grammars map[string]map[string][]*Rule

	// Outlines are the line-oriented grammars (see outline.go), keyed by the
	// extension they handle. They are kept apart from Grammars on purpose:
	// a document type with an outline grammar is not a code file the symbol
	// index should parse.
	Outlines map[string]*OutlineGrammar
}

// NewEngine compiles the embedded grammars and the custom grammar files at the
// paths customGrammars. A custom grammar for an extension the embedded ones
// already handle replaces it.
func NewEngine(customGrammars []string) (*Engine, error) {
	eng := &Engine{
		Grammars: make(map[string]map[string][]*Rule),
		Outlines: make(map[string]*OutlineGrammar),
	}
	var outlineTexts []string

	entries, err := grammarFiles.ReadDir("grammar")
	if err != nil {
		return nil, fmt.Errorf("failed to read grammar dir: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := grammarFiles.ReadFile("grammar/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("failed to read grammar %s: %w", entry.Name(), err)
		}
		if IsOutline(string(data)) {
			outlineTexts = append(outlineTexts, string(data))
			continue
		}
		eng.loadRules(string(data))
	}

	for _, cg := range customGrammars {
		data, err := os.ReadFile(cg) // #nosec G304 -- the caller names the grammar files of its project
		if err != nil {
			return nil, fmt.Errorf("failed to read custom grammar %s: %w", cg, err)
		}
		if IsOutline(string(data)) {
			outlineTexts = append(outlineTexts, string(data))
			continue
		}
		eng.loadRules(string(data))
	}
	if err := eng.loadOutlines(outlineTexts); err != nil {
		return nil, err
	}

	if len(eng.Grammars) == 0 {
		return nil, fmt.Errorf("no valid grammars found")
	}

	return eng, nil
}

// loadRules compiles one code grammar and registers it for every extension of
// its Extensions rule; a grammar without one handles no files.
func (e *Engine) loadRules(data string) {
	rules := parseGrammarText(data)
	if extRules, ok := rules["Extensions"]; ok && len(extRules) > 0 {
		for _, step := range extRules[0].Sequence {
			e.Grammars[step.Target] = rules
		}
	}
}

// TakeProblems returns the malformed spots the lexer met in everything parsed
// since the last call, and forgets them. A parse never fails on them -- the rest
// of the file is still read -- so this is how a caller learns that the text it
// just parsed is not clean.
func (e *Engine) TakeProblems() []Problem {
	p := e.problems
	e.problems = nil
	return p
}

// Supports reports whether a grammar is loaded for files with this extension
// (with the dot, as filepath.Ext gives it).
func (e *Engine) Supports(ext string) bool {
	_, ok := e.Grammars[ext]
	return ok
}

// noteProblems keeps what lex could not make sense of, unless the language's
// grammar says its text is not what the lexer reads (`Config = IgnoreLexerProblems`):
// a templ file's HTML is full of apostrophes and other text the Go-shaped lexer
// calls malformed, and reporting those as problems in the file would be noise.
func (e *Engine) noteProblems(lex *Lexer, rules map[string][]*Rule) {
	if ignoresLexerProblems(rules) {
		return
	}
	e.problems = append(e.problems, lex.Problems()...)
}
