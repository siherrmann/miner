package db

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/siherrmann/miner/model"
)

// commentMarkers are stripped from the front and back of each doc comment
// line to get at the words. Longest first, so "///" is not read as "//"
// followed by a stray "/".
var commentMarkers = []string{"///", "/**", "//", "/*", "*/", "#", "*"}

// stripCommentMarkers removes the comment syntax around the text of line.
func stripCommentMarkers(line string) string {
	line = strings.TrimSpace(line)
	for _, marker := range commentMarkers {
		line = strings.TrimPrefix(line, marker)
		line = strings.TrimSuffix(line, marker)
	}
	return strings.TrimSpace(line)
}

// docText joins the lines [startLine, endLine] (1-indexed, inclusive) of a
// file as prose: markers stripped, blank lines inside kept as paragraph
// breaks, blank lines at the ends dropped.
func docText(lines []string, startLine, endLine int) string {
	if startLine <= 0 || startLine > len(lines) {
		return ""
	}
	if endLine <= 0 || endLine > len(lines) || endLine < startLine {
		endLine = startLine
	}
	var out []string
	for _, raw := range lines[startLine-1 : endLine] {
		out = append(out, stripCommentMarkers(raw))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// docComment is the full doc comment above node, as prose -- the node's
// descriptor. "" when it has none.
func (db *DB) docComment(ctx context.Context, node *model.Node) string {
	if node.CommentStartLine <= 0 {
		return ""
	}
	content, err := db.Layout.Store.Read(ctx, node.FilePath)
	if err != nil {
		return ""
	}
	return docText(strings.Split(string(content), "\n"), node.CommentStartLine, node.CommentEndLine)
}

// commentBlock renders text as a doc comment in the style of the language of
// file, taken from that language's grammar (Engine.CommentStyle): the line
// prefix when it has one, the block delimiters otherwise. indent is put in
// front of every line so a nested or method declaration keeps its alignment.
func (db *DB) commentBlock(file, text, indent string) (string, error) {
	line, blockStart, blockEnd, ok := db.engine.CommentStyle(filepath.Ext(file))
	if !ok {
		return "", fmt.Errorf("no grammar for %s, so its comment style is unknown", file)
	}
	var out []string
	switch {
	case line != "":
		for _, l := range strings.Split(text, "\n") {
			if strings.TrimSpace(l) == "" {
				out = append(out, indent+line)
			} else {
				out = append(out, indent+line+" "+l)
			}
		}
	case blockStart != "" && blockEnd != "":
		out = append(out, indent+blockStart)
		for _, l := range strings.Split(text, "\n") {
			out = append(out, strings.TrimRight(indent+" * "+l, " "))
		}
		out = append(out, indent+" "+blockEnd)
	default:
		return "", fmt.Errorf("the grammar for %s declares no comment syntax", file)
	}
	return strings.Join(out, "\n"), nil
}

// setDocComment writes text as node's doc comment: over the existing one if
// there is one, directly above the declaration otherwise.
func (db *DB) setDocComment(ctx context.Context, node *model.Node, text string) error {
	content, err := db.Layout.Store.Read(ctx, node.FilePath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", node.FilePath, err)
	}
	lines := strings.Split(string(content), "\n")
	if node.Line < 1 || node.Line > len(lines) {
		return fmt.Errorf("%s:%s has a stale line number; run 'index' again and retry", node.FilePath, node.Name)
	}
	decl := lines[node.Line-1]
	indent := decl[:len(decl)-len(strings.TrimLeft(decl, " \t"))]

	block, err := db.commentBlock(node.FilePath, text, indent)
	if err != nil {
		return err
	}
	if node.CommentStartLine > 0 && node.CommentStartLine < node.Line {
		end := node.CommentEndLine
		if end < node.CommentStartLine {
			end = node.CommentStartLine
		}
		return db.UpdateLine(ctx, node.FilePath, node.CommentStartLine, end, block)
	}
	return db.insertAfterLine(ctx, node.FilePath, node.Line-1, block)
}
