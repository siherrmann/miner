package db

import (
	"context"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
)

// ListSymbol lists filePath's top-level declared symbols in source order.
// Unlike most lookups here it can't go through the by-name index (a
// specific file's contents, not a specific name, is what's being asked
// for), so it hydrates the full graph and scans every node's FilePath --
// exactly the same trade-off db.Search's candidateFiles/methodsOf already
// make for the same reason.
func (db *DB) ListSymbol(ctx context.Context, filePath string) []model.Symbol {
	filePath = storePath(filePath)
	db.hydrateAllNodes()

	var lines []string
	if content, err := db.Layout.Store.Read(ctx, filePath); err == nil {
		lines = strings.Split(string(content), "\n")
	}

	var entries []model.Symbol
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if n.FilePath != filePath {
				continue
			}
			entries = append(entries, model.Symbol{
				Type:       n.Type,
				Name:       n.Name,
				Scope:      n.Scope,
				Line:       n.Line,
				EndLine:    n.EndLine,
				DocComment: firstDocLine(lines, n.CommentStartLine, n.CommentEndLine),
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Line < entries[j].Line })
	return entries
}

// firstDocLine returns the first non-empty, comment-marker-stripped line of
// the doc comment spanning [startLine, endLine] (1-indexed, inclusive) in
// lines -- the same "front-load what the thing is for" idea
// memory.FindProjectDoc applies to a whole README, at the scale of one
// symbol. Marker handling is stripCommentMarkers': anything fancier than the
// common comment styles just renders with its marker still attached, which
// is a cosmetic miss, not a wrong answer.
func firstDocLine(lines []string, startLine, endLine int) string {
	for _, l := range strings.Split(docText(lines, startLine, endLine), "\n") {
		if l != "" {
			return l
		}
	}
	return ""
}
