package db

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
)

// DeleteComment removes comments, as the grammar of the language reads them (so
// a "//" inside a string is left alone). scope says where: a function or type
// (a name, or "path:Name": its doc comment and the comments inside it), a file,
// or a folder (every indexed file below it). With opts.DocOnly only the doc
// comments of declarations go and the comments inside function bodies stay.
//
// Comments that are directives to a tool (//go:build, //nolint, a shebang, the
// cgo preamble ...) are kept: removing them changes what the code does.
func (db *DB) DeleteComment(ctx context.Context, scope string, opts model.CommentOptions) (*model.CommentsDeleted, error) {
	targets, err := db.commentTargets(ctx, scope)
	if err != nil {
		return nil, err
	}
	result := &model.CommentsDeleted{Scope: scope}
	single := len(targets) == 1 && !targets[0].fromFolder
	note := fmt.Sprintf("delete comment %s", scope)
	for _, t := range targets {
		if db.Blacklist.Matches(t.path) || db.sealed(ctx, t.path) {
			result.Skipped = append(result.Skipped, t.path)
			continue
		}
		removed, kept, err := db.deleteCommentsIn(ctx, t, opts.DocOnly, note)
		var unreadable parser.ErrCommentsUnreadable
		var unsupported parser.ErrUnsupportedExtension
		switch {
		case errors.As(err, &unreadable):
			if single {
				return nil, err
			}
			result.Unreadable = appendUnique(result.Unreadable, string(unreadable))
			continue
		case errors.As(err, &unsupported):
			if single {
				return nil, err
			}
			continue
		case err != nil:
			return result, err
		}
		result.Kept += kept
		if removed > 0 {
			result.Removed += removed
			result.Files = append(result.Files, t.path)
		}
	}
	return result, nil
}

// appendUnique appends s to list unless it is already there.
func appendUnique(list []string, s string) []string {
	for _, e := range list {
		if e == s {
			return list
		}
	}
	return append(list, s)
}

// commentTarget is one file to clean, and the lines of it that are in scope
// (nil: all of it).
type commentTarget struct {
	path       string
	lines      *[2]int
	fromFolder bool
}

// commentTargets resolves scope (a file, a folder or a symbol) to the files
// and line ranges whose comments a comment command works on.
func (db *DB) commentTargets(ctx context.Context, scope string) ([]commentTarget, error) {
	if p, err := store.Clean(scope); err == nil {
		if e, statErr := db.Layout.Store.Stat(ctx, p); statErr == nil {
			if !e.Dir {
				return []commentTarget{{path: p}}, nil
			}
			var out []commentTarget
			for _, f := range db.candidateFiles(ctx) {
				if p == "" || strings.HasPrefix(f, p+"/") {
					out = append(out, commentTarget{path: f, fromFolder: true})
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
			if len(out) == 0 {
				return nil, fmt.Errorf("no indexed files in %s", scope)
			}
			return out, nil
		}
	}
	node, err := db.resolveNode(scope)
	if err != nil {
		return nil, fmt.Errorf("%s is not a folder, a file, or the name of a function or type (%w)", scope, err)
	}
	start, end := nodeLineRange(node)
	return []commentTarget{{path: node.FilePath, lines: &[2]int{start, end}}}, nil
}

// deleteCommentsIn removes the comments of one target and rewrites the file.
func (db *DB) deleteCommentsIn(ctx context.Context, t commentTarget, docOnly bool, note string) (removed, kept int, err error) {
	content, err := db.Layout.Store.Read(ctx, t.path)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to read %s: %w", t.path, err)
	}
	src := string(content)
	ext := filepath.Ext(t.path)
	comments, err := db.engine.Comments(src, ext)
	if err != nil {
		return 0, 0, err
	}
	docs := db.docRanges(t.path)

	var doomed []parser.Comment
	for _, c := range comments {
		if t.lines != nil && (c.StartLine < t.lines[0] || c.EndLine > t.lines[1]) {
			continue
		}
		if docOnly && !within(docs, c) {
			continue
		}
		if isDirective(src, c, ext) {
			kept++
			continue
		}
		doomed = append(doomed, c)
	}
	if len(doomed) == 0 {
		return 0, kept, nil
	}
	// From the end, so the offsets of the comments still to do stay true.
	for i := len(doomed) - 1; i >= 0; i-- {
		src = cutComment(src, doomed[i])
	}
	if err := db.rewriteFile(ctx, t.path, string(content), src, note); err != nil {
		return 0, kept, err
	}
	return len(doomed), kept, nil
}

// docRanges are the line ranges of the doc comments of the declarations in a file.
func (db *DB) docRanges(path string) [][2]int {
	db.hydrateAllNodes()
	var out [][2]int
	for _, nodes := range db.nodes {
		for _, n := range nodes {
			if n.FilePath == path && n.CommentStartLine > 0 {
				out = append(out, [2]int{n.CommentStartLine, n.CommentEndLine})
			}
		}
	}
	return out
}

// within reports whether comment c lies inside one of ranges.
func within(ranges [][2]int, c parser.Comment) bool {
	for _, r := range ranges {
		if c.StartLine >= r[0] && c.EndLine <= r[1] {
			return true
		}
	}
	return false
}

// cutComment removes c from src. A comment that has its lines to itself takes
// them with it; one after code takes the spaces before it too; one in the
// middle of a line leaves the code around it.
func cutComment(src string, c parser.Comment) string {
	lineStart := strings.LastIndexByte(src[:c.Start], '\n') + 1
	lineEnd := len(src)
	if i := strings.IndexByte(src[c.End:], '\n'); i >= 0 {
		lineEnd = c.End + i
	}
	before, after := src[lineStart:c.Start], src[c.End:lineEnd]
	switch {
	case strings.TrimSpace(before) == "" && strings.TrimSpace(after) == "":
		end := lineEnd
		if end < len(src) {
			end++ // the line break too
		}
		return src[:lineStart] + src[end:]
	case strings.TrimSpace(after) == "":
		return src[:lineStart+len(strings.TrimRight(before, " \t"))] + src[lineEnd:]
	default:
		return src[:c.Start] + src[c.End:]
	}
}

// A comment that is an instruction to a tool, not words for a reader. Removing
// one changes what the code does or how it is built, so deleting comments
// leaves them. The lists are short on purpose: add a spelling when a tool needs it.
var (
	// straight after the marker: //go:build  //nolint:x  //export Name  //line a.go:1
	tightDirective = regexp.MustCompile(`^(?:[a-z][a-z0-9_-]*:|nolint|noqa|export |line )`)
	// after a space, or in a block comment: // +build  // eslint-disable  /* @ts-ignore */
	spacedDirective = regexp.MustCompile(`^(?:\+build|@ts-|eslint-|prettier-|istanbul |pragma |#__PURE__|sourceMappingURL=|-\*-|noqa|nolint|type: )`)
)

// isDirective reports whether c must survive a comment cleanup: a shebang, a
// tool directive, a generated-code header or a cgo preamble.
func isDirective(src string, c parser.Comment, ext string) bool {
	text := src[c.Start:c.End]
	if c.Start == 0 && strings.HasPrefix(text, "#!") {
		return true // a shebang
	}
	raw := strings.TrimLeft(text, "/#*") // what follows the marker, spaces kept
	body := strings.TrimSpace(strings.TrimSuffix(raw, "*/"))
	switch {
	case tightDirective.MatchString(raw), spacedDirective.MatchString(body):
		return true
	case strings.Contains(body, "Code generated") && strings.Contains(body, "DO NOT EDIT"):
		return true
	case ext == ".go":
		// the cgo preamble: the comment directly above import "C"
		return strings.HasPrefix(strings.TrimLeft(src[c.End:], " \t\r\n"), "import \"C\"")
	}
	return false
}

// rewriteFile writes newContent over path through the steps every other edit
// takes: formatting, an atomic store write, a history entry, and the graph brought up
// to date.
func (db *DB) rewriteFile(ctx context.Context, path, oldContent, newContent, note string) error {
	if err := cleanPath(&path); err != nil {
		return err
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	if err := db.sealWrite(ctx, path, "change"); err != nil {
		return err
	}
	if err := db.Layout.Store.Write(ctx, path, []byte(newContent)); err != nil {
		return err
	}
	if db.History != nil {
		if _, err := db.History.record(ctx, model.OpUpdate, path, "", oldContent, newContent, note); err != nil {
			return err
		}
	}
	db.cleaner.PurgeFile(db, path)
	return db.parseFile(ctx, path)
}
