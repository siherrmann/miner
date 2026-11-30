package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/siherrmann/miner/core/atomread"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/model"
)

// Rows are what a model read out of an atom: the token ids and the contextual rows of one layer, the point cloud of the curve selection (core/recall).
// The miner computes none: it names the atoms and the frame they are read in, keeps the rows handed in, and maps them back out.
//
//	ListRow      the atoms (of a folder), with the text the model reads (model.RowAtom.Read); Pending: those without rows for a signature
//	CreateRow    store rows of atoms
//	OpenRow      the atoms of a folder and their rows, memory-mapped
//
// The unit is the atom as retrieval reads it (atomread.Docs: the chunks of a source file, else the atoms), read with its HEAD in front: in a document the nearest
// heading line above it, in source code the file path and -- for a piece inside a declaration -- the declaration's first code line (from the exact defines edges).
// The rows live in <knowledge folder>/rows, one store per signature (core/rowstore); the signature names the model and everything that changes the rows. They run on
// the workspace's local cache (knowledge.Workspace.OpenRow), and CreateRow pushes them to the store, so a workspace of the same store on another machine reads them too.

// rowKey is the identity of the rows of an atom: its hash and its head (the same text under another head reads differently).
func rowKey(a model.RowAtom) string {
	h := sha256.Sum256([]byte(a.Hash + "\x00" + a.Head))
	return hex.EncodeToString(h[:16])
}

// AtomRows are the rows of one atom: Tokens[i] is the token of row i, Rows holds len(Tokens) rows of the store's width.
type AtomRows struct {
	Atom   model.RowAtom
	Tokens []int32
	Rows   []float32
}

// under reports whether path lies in one of the folders of SkipPrefix.
func under(o model.RowFilter, path string) bool {
	for _, p := range o.SkipPrefix {
		p = strings.Trim(p, "/")
		if p != "" && (path == p || strings.HasPrefix(path, p+"/")) {
			return true
		}
	}
	return false
}

// skipped reports whether path has one of the extensions of SkipExt.
func skipped(o model.RowFilter, path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, x := range o.SkipExt {
		if ext != "" && ext == strings.ToLower(x) {
			return true
		}
	}
	return false
}

// ListRow lists the atoms of the scope o (each hash and head once, path order) with their heads, whether they have rows or not; with o.Pending only
// those without rows under the signature o.Sig: what the model has to read, nothing else.
func ListRow(ctx context.Context, ws *knowledge.Workspace, o model.RowFilter) ([]model.RowAtom, error) {
	atoms, err := scopeAtoms(ctx, ws, o)
	if err != nil || !o.Pending {
		return atoms, err
	}
	st, err := ws.OpenRow(ctx, o.Sig)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	var out []model.RowAtom
	for _, a := range atoms {
		if len(st.Missing([]string{rowKey(a)})) > 0 {
			out = append(out, a)
		}
	}
	return out, nil
}

// scopeAtoms lists the atoms of the scope o (each hash and head once, path order) with their heads.
func scopeAtoms(ctx context.Context, ws *knowledge.Workspace, o model.RowFilter) ([]model.RowAtom, error) {
	prefix := strings.Trim(o.Prefix, "/")
	seen := map[string]bool{}
	docs, _, err := atomread.Docs(ctx, ws, func(e catalog.Entry) bool {
		switch {
		case prefix != "" && e.Path != prefix && !strings.HasPrefix(e.Path, prefix+"/"):
			return false
		case seen[e.Blob]:
			return false
		case o.NoTests && IsTestFile(e.Path):
			return false
		case skipped(o, e.Path):
			return false
		case under(o, e.Path):
			return false
		}
		seen[e.Blob] = true
		return true
	})
	if err != nil {
		return nil, err
	}
	var out []model.RowAtom
	got := map[string]bool{}
	rd := &atomread.Reader{WS: ws}
	for _, d := range docs {
		data, err := rd.Bytes(ctx, o.Dir, d)
		if err != nil {
			return nil, err
		}
		text := string(data)
		var defines []catalog.Edge
		code := false
		if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			ms, err := catalog.GetMentions(tx, ws.RootID, d.Blob)
			if err != nil {
				return err
			}
			code = len(ms.Chunks) > 0
			for _, e := range ms.Edges {
				if e.Typ == catalog.EdgeDefines {
					defines = append(defines, e)
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		for _, a := range d.Atoms {
			if a.End > len(text) {
				return nil, fmt.Errorf("feed: atom %s: span %d-%d is outside %s (%d bytes): the mention set is stale (run 'index')", a.Hash, a.Start, a.End, d.Path, len(text))
			}
			ra := model.RowAtom{Atom: model.Atom{Hash: a.Hash, Text: text[a.Start:a.End], Path: d.Path, Line: 1 + strings.Count(text[:a.Start], "\n"),
				Heading: atomread.HeadingAt(text, a.Start), Test: IsTestFile(d.Path)}}
			if code {
				ra.Head = codeHead(d.Path, text, a.Start, defines)
			} else {
				ra.Head = docHead(d.Path, text, a.Start)
			}
			if k := rowKey(ra); !got[k] {
				got[k] = true
				out = append(out, ra)
			}
		}
		rd.Forget(d.Blob)
	}
	return out, nil
}

// codeHead is the head of a source chunk: "// <path>", and for a chunk that starts inside a declaration (the defines edge begins before its first non-blank
// byte) the declaration's first line that is neither blank nor a comment.
func codeHead(path, text string, start int, defines []catalog.Edge) string {
	head := "// " + path
	p := start
	for p < len(text) && strings.ContainsRune(" \t\r\n", rune(text[p])) {
		p++
	}
	for _, e := range defines {
		if e.Start < p && p < e.End && e.End <= len(text) {
			for _, l := range strings.Split(text[e.Start:e.End], "\n") {
				if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "/*") && !strings.HasPrefix(t, "*") {
					return head + "\n" + strings.TrimRight(l, "\r")
				}
			}
		}
	}
	return head
}

// docHead is the head of an atom of a document: "// <path>" as for source chunks, and the nearest Markdown heading line above it when there is one. Every
// atom starts with the same "//": the first position after the start of a sequence reads almost the same for every token (it has no context yet), so it
// must be the same token in every atom -- it is then one row shared by all units and leaves the unit scores -- instead of a word of the text that would
// match every question.
func docHead(path, text string, pos int) string {
	head := "// " + path
	if h := headingLine(text, pos); h != "" {
		head += "\n" + h
	}
	return head
}

// headingLine is the nearest Markdown heading line above pos, as written ("" when there is none).
func headingLine(text string, pos int) string {
	if atomread.HeadingAt(text, pos) == "" {
		return ""
	}
	head := text[:min(pos, len(text))]
	for {
		i := strings.LastIndex(head, "\n#")
		line := head
		if i >= 0 {
			line = head[i+1:]
		}
		if nl := strings.IndexByte(line, '\n'); nl >= 0 {
			line = line[:nl]
		}
		t := strings.TrimLeft(line, "#")
		if n := len(line) - len(t); n >= 1 && n <= 6 && strings.HasPrefix(t, " ") {
			return strings.TrimRight(line, " \r")
		}
		if i < 0 {
			return ""
		}
		head = head[:i]
	}
}

// CreateRow stores the rows of atoms under the signature sig (all of one width; the first put names it) and pushes them to the store. It returns how many were
// stored.
func CreateRow(ctx context.Context, ws *knowledge.Workspace, sig string, items []AtomRows) (int, error) {
	st, err := ws.OpenRow(ctx, sig)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if err := st.Put(rowKey(it.Atom), it.Tokens, it.Rows); err != nil {
			return n, errors.Join(fmt.Errorf("feed: rows of atom %s: %w", it.Atom.Hash, err), st.Close())
		}
		n++
	}
	if err := st.Close(); err != nil {
		return n, fmt.Errorf("feed: close the rows: %w", err)
	}
	return n, ws.PushRows(ctx, sig)
}

// RowView are the atoms of a scope and their rows, memory-mapped: Atoms[i] owns rows [Offs[i], Offs[i+1]) of the concatenation; CopyRange writes a range
// of the rows, in atom order, into a buffer (the bytes a point cloud is uploaded from, in chunks). Close releases the mapping.
type RowView struct {
	Atoms  []model.RowAtom
	D, N   int
	Offs   []int
	Tokens []int32
	view   *rowstore.View
}

// CopyRange writes the rows lo..hi-1 of all atoms, in atom order, into dst (len(dst) >= (hi-lo) * D * 4) and returns the bytes written: the rows are
// handed over in chunks.
func (v *RowView) CopyRange(lo, hi int, dst []byte) int { return v.view.CopyRange(lo, hi, dst) }

// Close releases the mapping.
func (v *RowView) Close() error { return v.view.Close() }

// ErrNoAtoms is what OpenRow reports when the scope holds no atom at all: there is nothing to map.
var ErrNoAtoms = errors.New("feed: no atoms in the scope")

// MissingRowsError is what OpenRow reports when atoms of the scope have no rows yet: Missing of Total (ListRow with Pending lists them, CreateRow stores them).
type MissingRowsError struct{ Missing, Total int }

// Error names how many atoms have no rows and what to call.
func (e *MissingRowsError) Error() string {
	return fmt.Sprintf("feed: %d of %d atoms have no rows under this signature (ListRow with Pending, CreateRow)", e.Missing, e.Total)
}

// OpenRow maps the rows of every atom of the scope under the signature sig. Atoms without rows are a *MissingRowsError.
func OpenRow(ctx context.Context, ws *knowledge.Workspace, sig string, o model.RowFilter) (*RowView, error) {
	st, err := ws.OpenRow(ctx, sig)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	atoms, err := scopeAtoms(ctx, ws, o)
	if err != nil {
		return nil, err
	}
	if len(atoms) == 0 {
		return nil, ErrNoAtoms
	}
	keys := make([]string, len(atoms))
	for i, a := range atoms {
		keys[i] = rowKey(a)
	}
	if m := st.Missing(keys); len(m) > 0 {
		return nil, &MissingRowsError{Missing: len(m), Total: len(atoms)}
	}
	v, err := st.View(keys)
	if err != nil {
		return nil, err
	}
	return &RowView{Atoms: atoms, D: v.D, N: v.N, Offs: v.Offs, Tokens: v.Tokens, view: v}, nil
}
