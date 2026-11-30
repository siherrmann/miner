package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/model"
)

// replaceSite is the one place a literal text occurs in the project, when that
// place is inside a function or type.
type replaceSite struct {
	File string
	Line int
	Node *model.Node
	// InDoc is true when the line is part of the doc comment of Node.
	InDoc bool
}

// soleDeclarationSite reports the place query occurs, if it occurs in exactly
// one place and that place belongs to a function or type. A replace is for the
// same text in several places: one place inside a declaration is better edited
// by name (update function, update type, update comment), which cannot hit
// anything else by accident. A single occurrence outside any declaration (a
// constant, an import) is not reported: there is no name to edit it by.
func (db *DB) soleDeclarationSite(ctx context.Context, query string) (replaceSite, bool) {
	results := db.searchLiteral(ctx, query)
	if len(results) != 1 || strings.Count(results[0].Content, query) != 1 {
		return replaceSite{}, false
	}
	hit := results[0]
	db.hydrateAllNodes()
	var best *model.Node
	bestSpan := 0
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if n.FilePath != hit.FilePath || declKind(n) == "" {
				continue
			}
			start, end := nodeLineRange(n)
			if hit.LineNumber < start || hit.LineNumber > end {
				continue
			}
			if span := end - start; best == nil || span < bestSpan {
				best, bestSpan = n, span
			}
		}
	}
	if best == nil {
		return replaceSite{}, false
	}
	inDoc := best.CommentStartLine > 0 && hit.LineNumber >= best.CommentStartLine && hit.LineNumber <= best.CommentEndLine
	return replaceSite{File: hit.FilePath, Line: hit.LineNumber, Node: best, InDoc: inDoc}, true
}

// advice names the command that edits the declaration the site sits in.
func (site replaceSite) advice() string {
	name := site.Node.Name
	switch {
	case site.InDoc:
		return fmt.Sprintf("update comment %s <text> rewrites its doc comment", name)
	case declKind(site.Node) == DeclType:
		return fmt.Sprintf("update type %s <new source> (send the whole declaration)", name)
	default:
		return fmt.Sprintf("update function %s <new source> (send the whole function)", name)
	}
}
