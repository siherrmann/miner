package db

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/siherrmann/miner/model"
)

// The two kinds of declaration the commands name. The graph calls everything
// it holds a node; a person (or a model) thinks in functions and types, so the
// commands say "function" and "type" and refuse to treat one as the other.
const (
	DeclFunction = "function"
	DeclType     = "type"
)

// declKind says whether node is a function (a function, a method, a kernel) or
// a type (a struct, an interface). "" for anything else.
func declKind(node *model.Node) string {
	switch node.Type {
	case "func", "kernel":
		return DeclFunction
	case "type", "interface":
		return DeclType
	}
	return ""
}

// KindMismatchError is returned when a name is a function and a type was asked
// for, or the other way round. Verb is the command that asked (update,
// delete, move, query); with it the error names the command that fits.
type KindMismatchError struct {
	Name       string
	Have, Want string
	Verb       string
}

// Error says what the declaration is and what was asked for, and for a
// function or a type the command that takes it.
func (e *KindMismatchError) Error() string {
	msg := fmt.Sprintf("%s is a %s, not a %s", e.Name, e.Have, e.Want)
	if e.Verb != "" && (e.Have == DeclFunction || e.Have == DeclType) {
		msg += fmt.Sprintf(" -- use: %s %s %s", e.Verb, e.Have, e.Name)
	}
	return msg
}

// GetFunction looks up the function ref names: a bare name, or "path:Name" to
// pick one when the bare name is defined in more than one file (a bare
// ambiguous name is an *model.AmbiguousError that lists the forms to retry
// with). A type is a *KindMismatchError.
func (db *DB) GetFunction(ref string) (*model.Node, error) {
	return db.resolveDeclaration(ref, DeclFunction, "get")
}

// GetType is Function for a type.
func (db *DB) GetType(ref string) (*model.Node, error) {
	return db.resolveDeclaration(ref, DeclType, "get")
}

// resolveDeclaration is resolveNode that also checks the kind: want is
// DeclFunction, DeclType, or "" for either; verb is the command asking, for
// the advice of a *KindMismatchError.
func (db *DB) resolveDeclaration(ref, want, verb string) (*model.Node, error) {
	node, err := db.resolveNode(ref)
	if err != nil {
		return nil, err
	}
	if have := declKind(node); want != "" && have != want {
		if have == "" {
			have = node.Type
		}
		return nil, &KindMismatchError{Name: node.Name, Have: have, Want: want, Verb: verb}
	}
	return node, nil
}

// UpdateComment writes the doc comment c names: c.Text over the one the
// function or type c.Ref has, or above it if it has none. With c.Batch, c.Ref
// is a file and c.Text has one "Name: text" per declaration of it; a line that
// does not start with a name and a colon continues the text above it. A name
// that is not in the file is reported in NotFound, and the others are still
// written. It returns c with Node (one declaration) or Done and NotFound (a
// batch) filled.
func (db *DB) UpdateComment(ctx context.Context, c *model.Comment) (*model.Comment, error) {
	if c.Batch {
		return c, db.updateComments(ctx, c)
	}
	node, err := db.resolveDeclaration(c.Ref, "", "update")
	if err != nil {
		return nil, err
	}
	if declKind(node) == "" {
		return nil, fmt.Errorf("%s is a %s: only functions and types have a doc comment", node.Name, node.Type)
	}
	if err := db.writeComment(ctx, node, strings.TrimSpace(c.Text)); err != nil {
		return nil, err
	}
	c.Node = node
	return c, nil
}

// A line of a batch that starts a new comment: a name, a colon, then the text.
var commentEntry = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.]*):[ \t]+(.*)$`)

// updateComments writes the batch c (see UpdateComment) into the file c.Ref
// and records in c what was written and what was not found.
func (db *DB) updateComments(ctx context.Context, c *model.Comment) error {
	file := c.Ref
	if err := cleanPath(&file); err != nil {
		return err
	}
	if e, err := db.Layout.Store.Stat(ctx, file); err != nil || e.Dir {
		return fmt.Errorf("no such file: %s", file)
	}
	type entry struct{ name, text string }
	var entries []entry
	for _, line := range strings.Split(strings.ReplaceAll(c.Text, "\r\n", "\n"), "\n") {
		if m := commentEntry.FindStringSubmatch(line); m != nil {
			entries = append(entries, entry{m[1], m[2]})
		} else if len(entries) > 0 {
			last := &entries[len(entries)-1]
			last.text += "\n" + strings.TrimRight(line, " \t")
		} else if strings.TrimSpace(line) != "" {
			return fmt.Errorf("each line should read Name: text -- %q does not", line)
		}
	}
	if len(entries) == 0 {
		return fmt.Errorf("nothing to write: give one line per declaration, as Name: text")
	}
	for _, e := range entries {
		node, err := db.resolveNode(file + ":" + e.name)
		if err != nil || declKind(node) == "" {
			c.NotFound = append(c.NotFound, e.name)
			continue
		}
		if err := db.writeComment(ctx, node, strings.TrimSpace(e.text)); err != nil {
			return fmt.Errorf("%s: %w", e.name, err)
		}
		c.Done = append(c.Done, e.name)
	}
	return nil
}

// DeleteLine removes lines start..end (1-based, inclusive) of a file.
func (db *DB) DeleteLine(ctx context.Context, filePath string, start, end int) error {
	return db.UpdateLine(ctx, filePath, start, end, "")
}

// writeComment writes text as the doc comment of node and keeps the descriptors
// consistent: the description of the file that was current a moment ago is not
// made untrue by a comment, and a planned description of the declaration is
// replaced by the comment itself.
func (db *DB) writeComment(ctx context.Context, node *model.Node, text string) error {
	descs, err := db.descs(ctx)
	if err != nil {
		return err
	}
	fileDesc := descs.Get(normalizePath(node.FilePath))
	wasCurrent := fileDesc != nil && !fileDesc.Planned && fileDesc.Hash == db.fingerprint(ctx, node.FilePath)
	if err := db.setDocComment(ctx, node, db.plainCommentText(node.FilePath, text)); err != nil {
		return err
	}
	if wasCurrent {
		fileDesc.Hash = db.fingerprint(ctx, node.FilePath)
		descs.dirty = true
	}
	descs.remove(normalizePath(node.FilePath) + ":" + node.Name)
	return nil
}

// plainCommentText is text without the comment markers of the language of file.
// A model writing a comment writes it as one ("// Run does x."), and the marker
// is added again when the comment goes into the file, which gave "// // Run ...".
func (db *DB) plainCommentText(file, text string) string {
	line, blockStart, blockEnd, ok := db.engine.CommentStyle(filepath.Ext(file))
	if !ok {
		return text
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if blockStart != "" {
			l = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(l, blockStart), blockEnd))
			if strings.HasPrefix(l, "* ") {
				l = strings.TrimSpace(l[2:])
			}
		}
		if line != "" {
			for strings.HasPrefix(l, line) {
				l = strings.TrimSpace(strings.TrimPrefix(l, line))
			}
		}
		lines[i] = l
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
