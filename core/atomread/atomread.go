// Package atomread is the ONE reader of the atoms in the catalog. The atoms of a document are the chunks of its mention set (the declarations of a source file) or, when it has
// none, its atoms (the paragraphs of a document): content hash plus byte range of the blob. Everything that consumes the atoms of the graph -- the retrieval index, the memory
// head (feed.ListAtom) -- reads them through here, so no consumer has a second idea of what an atom is.
package atomread

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
)

// Atom is one unit: its content hash and byte range in the blob of its document.
type Atom struct {
	Hash       string
	Start, End int
}

// Doc is one file of the catalog with its atoms in reading order.
type Doc struct {
	Path  string
	Blob  string
	Tree  bool // the bytes live in the working tree (store=tree, the code pipeline), not in the blob store
	Atoms []Atom
}

// Docs returns, in path order, every file entry of the pipelines knowledge and code that accept (nil: all) lets through and whose mention set exists. Files without a mention
// set (the graph build has not derived them: a document the pipeline does not read) are counted in unread. A blob that sits under several paths is returned once per path.
func Docs(ctx context.Context, ws *knowledge.Workspace, accept func(e catalog.Entry) bool) (docs []Doc, unread int, err error) {
	err = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
		if err != nil {
			return err
		}
		sort.Slice(es, func(i, j int) bool { return es[i].Path < es[j].Path })
		sets := map[string][]Atom{}
		for _, e := range es {
			if e.Blob == "" || (e.PipelineEff != catalog.PipelineKnowledge && e.PipelineEff != catalog.PipelineCode) || (accept != nil && !accept(e)) {
				continue
			}
			atoms, ok := sets[e.Blob]
			if !ok {
				ms, err := catalog.GetMentions(tx, ws.RootID, e.Blob)
				if errors.Is(err, catalog.ErrNotFound) {
					unread++
					continue
				}
				if err != nil {
					return fmt.Errorf("atomread: mention set of %s: %w", e.Path, err)
				}
				refs := ms.Chunks
				if len(refs) == 0 {
					refs = ms.Atoms
				}
				for _, a := range refs {
					if a.Hash != "" && a.Start >= 0 && a.End > a.Start {
						atoms = append(atoms, Atom{Hash: a.Hash, Start: a.Start, End: a.End})
					}
				}
				sets[e.Blob] = atoms
			}
			docs = append(docs, Doc{Path: e.Path, Blob: e.Blob, Tree: e.Attrs["store"] == "tree", Atoms: atoms})
		}
		return nil
	})
	return docs, unread, err
}

// Reader reads the text of atoms from the blob store (a blob is fetched once).
type Reader struct {
	WS    *knowledge.Workspace
	blobs map[string][]byte // the fetched blobs by hash, until Forget
}

// Forget drops a cached blob (callers that walk document by document keep memory flat).
func (r *Reader) Forget(blob string) { delete(r.blobs, blob) }

// Bytes returns the bytes of the document d: from the blob store, or -- for a document whose bytes live in the working tree (Doc.Tree) -- from the project store
// below the folder dir (a store path, "" = the project root), verified against the blob hash (knowledge.Workspace.ReadTree). A blob is fetched once per Reader, like Text.
func (r *Reader) Bytes(ctx context.Context, dir string, d Doc) ([]byte, error) {
	if r.blobs == nil {
		r.blobs = map[string][]byte{}
	}
	if b, ok := r.blobs[d.Blob]; ok {
		return b, nil
	}
	var b []byte
	var err error
	if d.Tree {
		b, err = r.WS.ReadTree(ctx, dir, d.Path, d.Blob)
	} else {
		b, err = r.WS.Blobs.Get(ctx, d.Blob)
	}
	if err != nil {
		return nil, fmt.Errorf("atomread: %s: %w", d.Path, err)
	}
	r.blobs[d.Blob] = b
	return b, nil
}

// HeadingAt returns the nearest Markdown heading above byte offset pos of text, without the leading '#' marks ("" when there is none: source code).
func HeadingAt(text string, pos int) string {
	pos = min(max(pos, 0), len(text))
	head := text[:pos]
	for {
		i := strings.LastIndex(head, "\n#")
		var line string
		if i < 0 {
			if !strings.HasPrefix(head, "#") {
				return ""
			}
			line = head
			i = 0
		} else {
			line = head[i+1:]
		}
		if nl := strings.IndexByte(line, '\n'); nl >= 0 {
			line = line[:nl]
		}
		t := strings.TrimLeft(line, "#")
		if n := len(line) - len(t); n >= 1 && n <= 6 && strings.HasPrefix(t, " ") {
			return strings.TrimSpace(t)
		}
		if i == 0 {
			return ""
		}
		head = head[:i]
	}
}
