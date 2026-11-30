package db

import (
	"context"
	"crypto/rand"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// DeleteFunction removes the function ref names, with its doc comment, from
// its file. ref is a bare name, or "path:Name" to target a specific
// occurrence when the bare name is defined in more than one file (in which
// case a bare name is refused, not guessed). A type is refused with the
// command that deletes one. It returns the declaration as it was.
func (db *DB) DeleteFunction(ctx context.Context, ref string) (*model.Node, error) {
	return db.deleteDeclaration(ctx, ref, DeclFunction)
}

// DeleteType is DeleteFunction for a type.
func (db *DB) DeleteType(ctx context.Context, ref string) (*model.Node, error) {
	return db.deleteDeclaration(ctx, ref, DeclType)
}

// deleteDeclaration is DeleteFunction and DeleteType: kind is DeclFunction
// or DeclType.
func (db *DB) deleteDeclaration(ctx context.Context, ref, kind string) (*model.Node, error) {
	node, err := db.resolveDeclaration(ref, kind, "delete")
	if err != nil {
		return nil, err
	}
	startLine, endLine := nodeLineRange(node)
	return node, db.UpdateLine(ctx, node.FilePath, startLine, endLine, "")
}

// UpdateFunction replaces the whole function ref names, its doc comment
// included, with source. ref is a bare name, or "path:Name" when the bare name
// is ambiguous. A type is refused with the command that updates one. It
// returns the declaration as it was.
func (db *DB) UpdateFunction(ctx context.Context, ref, source string) (*model.Node, error) {
	return db.updateDeclaration(ctx, ref, source, DeclFunction)
}

// UpdateType is UpdateFunction for a type.
func (db *DB) UpdateType(ctx context.Context, ref, source string) (*model.Node, error) {
	return db.updateDeclaration(ctx, ref, source, DeclType)
}

// updateDeclaration is UpdateFunction and UpdateType: kind is DeclFunction
// or DeclType.
func (db *DB) updateDeclaration(ctx context.Context, ref, source, kind string) (*model.Node, error) {
	node, err := db.resolveDeclaration(ref, kind, "update")
	if err != nil {
		return nil, err
	}
	startLine, endLine := nodeLineRange(node)
	return node, db.UpdateLine(ctx, node.FilePath, startLine, endLine, source)
}

// MoveFunction relocates the function ref names, with its doc comment, out of
// its file and re-inserts it immediately after afterLine of destFile (0 = top
// of file) -- which may be its own file, to reposition it, or a different
// file. destFile must already exist (create it with CreateFile first). A type
// is refused with the command that moves one. It returns the declaration at
// its new place, as the index holds it after the move.
//
// Call sites and imports that reference it are not rewritten. Both halves are
// recorded as ordinary model.OpUpdate History entries on their files, not model.OpMove
// (which means "this whole file relocated, bytes unchanged" -- neither is
// true here), so each is independently revertible like any other line edit.
//
// ref is a bare name, or "path:Name" -- required when the bare name is
// defined in more than one file, since a bare ambiguous name is refused
// rather than guessed; the refusal lists the "path:Name" forms to retry with.
func (db *DB) MoveFunction(ctx context.Context, ref, destFile string, afterLine int) (*model.Node, error) {
	return db.moveDeclaration(ctx, ref, destFile, afterLine, DeclFunction)
}

// MoveType is MoveFunction for a type.
func (db *DB) MoveType(ctx context.Context, ref, destFile string, afterLine int) (*model.Node, error) {
	return db.moveDeclaration(ctx, ref, destFile, afterLine, DeclType)
}

// moveDeclaration is MoveFunction and MoveType: kind is DeclFunction or
// DeclType.
func (db *DB) moveDeclaration(ctx context.Context, ref, destFile string, afterLine int, kind string) (*model.Node, error) {
	node, err := db.resolveDeclaration(ref, kind, "move")
	if err != nil {
		return nil, err
	}

	startLine, endLine := nodeLineRange(node)
	srcFile := node.FilePath
	nodeLineCount := endLine - startLine + 1

	// Check both ends, and that destFile actually exists, before mutating
	// anything -- a failure discovered mid-move would leave the declaration
	// gone from srcFile without having landed anywhere, same reasoning as the
	// upfront src+dst blacklist checks of MoveFile.
	if err := cleanPath(&srcFile); err != nil {
		return nil, err
	}
	if err := cleanPath(&destFile); err != nil {
		return nil, err
	}
	if err := db.Blacklist.Check(srcFile); err != nil {
		return nil, err
	}
	if err := db.Blacklist.Check(destFile); err != nil {
		return nil, err
	}
	if err := db.sealWrite(ctx, srcFile, "move from"); err != nil {
		return nil, err
	}
	if err := db.sealWrite(ctx, destFile, "move into"); err != nil {
		return nil, err
	}
	destBytes, err := db.Layout.Store.Read(ctx, destFile)
	if err != nil {
		return nil, fmt.Errorf("destination file %s not found (create it first with 'create file'): %w", destFile, err)
	}
	destLineCount := len(strings.Split(string(destBytes), "\n"))

	sameFile := srcFile == destFile
	if sameFile && afterLine >= startLine && afterLine <= endLine {
		return nil, fmt.Errorf("destination line %d falls inside %s's own range (%d-%d)", afterLine, node.Name, startLine, endLine)
	}
	if afterLine < 0 || afterLine > destLineCount {
		return nil, fmt.Errorf("afterLine %d out of bounds for %s (0-%d)", afterLine, destFile, destLineCount)
	}
	if sameFile && afterLine > endLine {
		// Deleting the declaration below shifts every later line up by
		// nodeLineCount, including afterLine -- adjust so the insertion
		// still lands after the same source line the caller pointed at.
		afterLine -= nodeLineCount
	}

	content, err := db.Source(ctx, node)
	if err != nil {
		return nil, err
	}

	if err := db.UpdateLine(ctx, srcFile, startLine, endLine, ""); err != nil {
		return nil, err
	}
	if err := db.insertAfterLine(ctx, destFile, afterLine, content); err != nil {
		return nil, fmt.Errorf("removed %s from %s but failed to insert it into %s -- it only survives in history now, see 'list change --file %s': %w",
			node.Name, srcFile, destFile, srcFile, err)
	}
	return db.movedNode(node, destFile, afterLine+1)
}

// movedNode is node as the index holds it after a move put it into file
// starting at line start (its doc comment first): the declaration of the same
// name, scope and type there that starts at that line.
func (db *DB) movedNode(node *model.Node, file string, start int) (*model.Node, error) {
	for _, n := range db.nodesNamed(node.Name) {
		first := n.Line
		if n.CommentStartLine != 0 {
			first = n.CommentStartLine
		}
		if n.FilePath == file && n.Scope == node.Scope && n.Type == node.Type && first == start {
			return n, nil
		}
	}
	return nil, fmt.Errorf("moved %s to %s:%d, but the index holds no declaration there: %w", node.Name, file, start, model.ErrNotFound)
}

// maxFilesWithoutAll is how many files a Replace may rewrite before it has
// to be asked for explicitly (ReplaceOptions.All). A replace is codebase-wide
// and literal: with a common string ("// TODO", "err") it rewrites far more
// than the caller pictured, and there is no taking that back one edit at a
// time.
const maxFilesWithoutAll = 5

// ReplaceOptions are the options of Replace.
type ReplaceOptions struct {
	// All allows a replace that rewrites more than a handful of files, or
	// only one place inside a declaration (which is better edited by name).
	All bool
}

// Replace performs a codebase-wide literal search and replace on all indexed
// files. Without opts.All it refuses, changing nothing, a replace that would
// rewrite more than a handful of files or the single place inside a function
// or type, and one that matches nothing says which lines come closest.
//
// A blacklisted file is skipped rather than aborting the whole operation --
// unlike DeleteFolder/MoveFolder, Replace legitimately spans many independent
// files, so partial success is safe and useful. skipped returns those paths
// so the caller can report them.
func (db *DB) Replace(ctx context.Context, query, replacement string, opts ReplaceOptions) (count int, skipped []string, err error) {
	if !opts.All {
		if err := db.replaceGuard(ctx, query); err != nil {
			return 0, nil, err
		}
	}
	results := db.searchLiteral(ctx, query)
	if len(results) == 0 {
		return 0, nil, fmt.Errorf("nothing was changed: no text in the indexed files matches %q exactly -- a replace is literal, so spaces, tabs, line breaks and case all count.%s", query, db.closestLines(ctx, query))
	}

	// Group results by file to avoid multiple reads/writes
	filesToUpdate := make(map[string]bool)
	for _, res := range results {
		filesToUpdate[res.FilePath] = true
	}

	note := fmt.Sprintf("replace %q with %q", query, replacement)
	for filePath := range filesToUpdate {
		if db.Blacklist.Matches(filePath) || db.sealed(ctx, filePath) {
			skipped = append(skipped, filePath)
			continue
		}
		contentBytes, readErr := db.Layout.Store.Read(ctx, filePath)
		if readErr != nil {
			return 0, skipped, fmt.Errorf("failed to read %s: %w", filePath, readErr)
		}
		oldContent := string(contentBytes)

		newContent := strings.ReplaceAll(oldContent, query, replacement)

		if writeErr := db.Layout.Store.Write(ctx, filePath, []byte(newContent)); writeErr != nil {
			return 0, skipped, writeErr
		}

		if db.History != nil {
			if _, err := db.History.record(ctx, model.OpUpdate, filePath, "", oldContent, newContent, note); err != nil {
				return 0, skipped, err
			}
		}

		// Re-parse the file to update graph
		db.cleaner.PurgeFile(db, filePath)

		if parseErr := db.parseFile(ctx, filePath); parseErr != nil {
			return 0, skipped, fmt.Errorf("failed to re-parse %s: %w", filePath, parseErr)
		}
	}

	return len(results), skipped, nil
}

// replaceGuard refuses a Replace the caller probably did not mean: one that
// rewrites more than maxFilesWithoutAll files, or one whose only occurrence
// sits inside a declaration that is better edited by name.
func (db *DB) replaceGuard(ctx context.Context, query string) error {
	if targets := db.replaceTargets(ctx, query); len(targets) > maxFilesWithoutAll {
		return fmt.Errorf("nothing was changed: %q appears in %d files (%s, ...). "+
			"A replace changes every one of them. If you meant one place, edit it by position "+
			"(update line / update function / update type); if you really mean all of them, run the same command with --all",
			query, len(targets), strings.Join(targets[:3], ", "))
	}
	if site, ok := db.soleDeclarationSite(ctx, query); ok {
		return fmt.Errorf("nothing was changed: %q occurs only once, at %s:%d, inside %s. "+
			"A replace is for the same text in several places; edit a single place by name instead: %s. "+
			"If you really mean this one literal replacement, run the same command with --all",
			query, site.File, site.Line, site.Node.Name, site.advice())
	}
	return nil
}

// closestLines is, for a replace that matched nothing, the lines that contain
// the longest word of what was searched for -- the likely places the caller
// meant, with the text as it really is written there.
func (db *DB) closestLines(ctx context.Context, query string) string {
	word := ""
	for _, w := range strings.FieldsFunc(query, func(r rune) bool {
		return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) {
		if len(w) > len(word) {
			word = w
		}
	}
	if len(word) < 3 {
		return ""
	}
	results, err := db.searchRegex(ctx, word, SearchOptions{IgnoreCase: true})
	if err != nil || len(results) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, " Lines that contain %q, as they are written:", word)
	for i, r := range results {
		if i == 3 {
			break
		}
		fmt.Fprintf(&sb, "\n  %s:%d: %s", r.FilePath, r.LineNumber, strings.TrimSpace(r.Content))
	}
	return sb.String()
}

// MoveFile renames the file src to dst and updates the graph immediately. A
// folder is refused with the command that moves one. It returns the files
// whose references opts.UpdateRefs rewrote. A destination that already
// exists is an *ExistsError, so a move never replaces a file by accident.
func (db *DB) MoveFile(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error) {
	if err := cleanPath(&src); err != nil {
		return nil, err
	}
	if err := cleanPath(&dst); err != nil {
		return nil, err
	}
	info, err := db.requireKind(ctx, "move", src, dst, kindName(false))
	if err != nil {
		return nil, err
	}
	if err := db.Blacklist.Check(src); err != nil {
		return nil, err
	}
	return db.move(ctx, src, dst, info, opts)
}

// MoveFolder is MoveFile for a folder and everything in it. Like DeleteFolder
// it refuses the whole operation upfront if any path in it is blacklisted,
// rather than leaving a half-moved tree behind.
func (db *DB) MoveFolder(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error) {
	if err := cleanPath(&src); err != nil {
		return nil, err
	}
	if err := cleanPath(&dst); err != nil {
		return nil, err
	}
	info, err := db.requireKind(ctx, "move", src, dst, kindName(true))
	if err != nil {
		return nil, err
	}
	if blocked, err := db.checkTreeBlacklist(ctx, src); err != nil {
		return nil, err
	} else if blocked != "" {
		return nil, fmt.Errorf("refusing to move %s: contains blacklisted path %s -- ask the user to make this change directly", src, blocked)
	}
	return db.move(ctx, src, dst, info, opts)
}

// move is MoveFile and MoveFolder once the source is checked: the
// destination's blacklist and seals, making room at it, the rename and the
// descriptors that follow the moved path.
func (db *DB) move(ctx context.Context, src, dst string, info store.Entry, opts model.MoveOptions) ([]string, error) {
	if err := db.Blacklist.Check(dst); err != nil {
		return nil, err
	}
	if err := db.sealTree(ctx, src, "move"); err != nil {
		return nil, err
	}
	if err := db.sealWrite(ctx, dst, "move into"); err != nil {
		return nil, err
	}
	if err := db.clearDestination(ctx, src, dst, info, opts.Force); err != nil {
		return nil, err
	}

	var refs []string
	var err error
	if info.Dir {
		refs, err = db.moveDirectory(ctx, src, dst, opts.UpdateRefs)
	} else {
		refs, err = db.moveFile(ctx, src, dst, opts.UpdateRefs)
	}
	if err != nil {
		return refs, err
	}
	// What was said about a path is about the thing, not the address: a
	// moved file keeps its descriptor, and so does everything under a moved
	// folder.
	if descs, derr := db.descs(ctx); derr == nil {
		descs.rekey(normalizePath(src), normalizePath(dst))
	}
	return refs, nil
}

// rename moves src to dst in the store. A rename that only changes the case
// of the name goes through a temporary name: on a file system that ignores
// case the destination is the source itself, which Move refuses as existing.
func (db *DB) rename(ctx context.Context, src, dst string) error {
	if !strings.EqualFold(src, dst) {
		return db.Layout.Store.Move(ctx, src, dst)
	}
	tmp := dst + ".miner-rename-" + rand.Text()
	if err := db.Layout.Store.Move(ctx, src, tmp); err != nil {
		return err
	}
	return db.Layout.Store.Move(ctx, tmp, dst)
}

// moveFile is move for a single file.
func (db *DB) moveFile(ctx context.Context, src, dst string, updateRefs bool) ([]string, error) {
	var content []byte
	if db.History != nil {
		var readErr error
		content, readErr = db.Layout.Store.Read(ctx, src)
		if readErr != nil {
			return nil, fmt.Errorf("failed to read %s: %w", src, readErr)
		}
	}

	if err := db.rename(ctx, src, dst); err != nil {
		return nil, fmt.Errorf("failed to move %s to %s: %w", src, dst, err)
	}

	if db.History != nil {
		if _, err := db.History.record(ctx, model.OpMove, src, dst, string(content), string(content), "move"); err != nil {
			return nil, err
		}
	}

	db.cleaner.PurgeFile(db, src)
	if err := db.parseFile(ctx, dst); err != nil {
		return nil, err
	}

	if !updateRefs {
		return nil, nil
	}
	return db.cleaner.UpdateReferences(ctx, db, src, dst)
}

// moveDirectory is move for a folder and everything in it.
func (db *DB) moveDirectory(ctx context.Context, src, dst string, updateRefs bool) ([]string, error) {
	// Snapshot the files that exist before the move, relative to src, so
	// each one can be recorded individually once it lands at its new path.
	type moved struct{ oldPath, rel string }
	var files []moved
	if db.History != nil {
		entries, err := db.Layout.Store.List(ctx, src, true)
		if err != nil {
			return nil, fmt.Errorf("failed to list %s before moving it: %w", src, err)
		}
		for _, e := range entries {
			if !e.Dir {
				files = append(files, moved{oldPath: e.Path, rel: strings.TrimPrefix(e.Path, src+"/")})
			}
		}
	}

	if err := db.rename(ctx, src, dst); err != nil {
		return nil, fmt.Errorf("failed to move %s to %s: %w", src, dst, err)
	}

	db.cleaner.PurgeTree(db, src)

	if db.History != nil {
		for _, m := range files {
			newPath := path.Join(dst, m.rel)
			content, readErr := db.Layout.Store.Read(ctx, newPath)
			if readErr != nil {
				continue
			}
			if _, err := db.History.record(ctx, model.OpMove, m.oldPath, newPath, string(content), string(content), "move directory "+src); err != nil {
				return nil, err
			}
		}
	}

	if err := db.Index(ctx, dst); err != nil {
		return nil, err
	}

	if !updateRefs {
		return nil, nil
	}
	return db.cleaner.UpdateReferences(ctx, db, src, dst)
}

// replaceTargets lists the files Replace(query, ...) would rewrite, without
// changing anything: every indexed file containing query, minus the blacklisted
// and out-of-root ones Replace skips.
func (db *DB) replaceTargets(ctx context.Context, query string) []string {
	seen := map[string]bool{}
	var files []string
	for _, res := range db.searchLiteral(ctx, query) {
		if seen[res.FilePath] {
			continue
		}
		seen[res.FilePath] = true
		if db.Blacklist.Matches(res.FilePath) || db.sealed(ctx, res.FilePath) {
			continue
		}
		files = append(files, res.FilePath)
	}
	sort.Strings(files)
	return files
}
