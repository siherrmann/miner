package db

import (
	"context"
	"fmt"
	"text/scanner"

	"github.com/siherrmann/miner/parser"
)

// ListUsage on-demand parses a function to find all occurrences of a variable.
func (db *DB) ListUsage(ctx context.Context, varName, scopeName string) ([]int, error) {
	// 1. Find the variable to get its file path
	vars := db.ListVariable(varName, scopeName)
	if len(vars) == 0 {
		return nil, fmt.Errorf("variable %s not found in scope %s", varName, scopeName)
	}

	// We'll just take the first one that matches the scope
	varNode := vars[0]
	filePath := varNode.FilePath

	content, err := db.Layout.Store.Read(ctx, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", filePath, err)
	}

	// We need the rules to instantiate Lexer to parse comments properly.
	// We can get the extension from filePath:
	ext := ""
	lastDot := -1
	for i := len(filePath) - 1; i >= 0; i-- {
		if filePath[i] == '.' {
			lastDot = i
			break
		}
	}
	if lastDot != -1 {
		ext = filePath[lastDot:]
	}
	rules, ok := db.engine.Grammars[ext]
	if !ok {
		return nil, fmt.Errorf("unsupported file extension for usages search: %s", ext)
	}

	lex := parser.NewLexer(string(content), rules)

	// 1. Fast-forward to the scope's identifier
	for lex.Peek().Type != scanner.EOF {
		tok := lex.Next()
		if tok.Type == scanner.Ident && tok.Value == scopeName {
			break
		}
	}

	// 2. Fast-forward to the start of the block
	for lex.Peek().Type != scanner.EOF {
		tok := lex.Next()
		if tok.Value == "BLOCK_START" {
			break
		}
	}

	var usages []int
	depth := 1

	// 3. Scan inner block
	for depth > 0 {
		tok := lex.Next()
		if tok.Type == scanner.EOF {
			break
		}

		if tok.Value == "BLOCK_START" {
			depth++
		} else if tok.Value == "BLOCK_END" {
			depth--
		} else if tok.Type == scanner.Ident && tok.Value == varName {
			usages = append(usages, tok.Line)
		}
	}

	return usages, nil
}
