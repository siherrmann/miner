// outline derives the knowledge structure of documents: the sections of
// their headings (dynamic depth), written as links of the catalog (defines /
// contains). It runs only under pipeline=knowledge. What a heading looks like is
// defined by the outline grammar in parser/grammar (md.grammar); this package
// contains no rule about any particular kind of document. Running text is free
// text: there is no citation or cross-reference resolution.

package graph

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/parser"
)

// OutlineVersion of the derived data; a change re-derives every document.
const OutlineVersion = "outline-v2"

// blockPuts is the least number of link puts per transaction when a corpus is
// imported (see outliner.process).
const blockPuts = 1000

// Doc names one document version to process.
type Doc struct {
	Path string
	Blob string
}

// outliner derives the structure of documents and hands their grammar
// entities to its Publisher.
type outliner struct {
	Engine    *parser.Engine // the outline grammars
	WS        *knowledge.Workspace
	Publisher *Publisher // where the entities go
	// Read returns the bytes of a document (default: the workspace's blob store).
	Read func(ctx context.Context, d Doc) ([]byte, error)
}

// EntityDoc is one document version with what the grammar derived from it.
type EntityDoc struct {
	Doc  Doc
	Ents ents.Doc
}

// OutlineStats is what outliner.process produced.
type OutlineStats struct {
	Docs     int
	Skipped  int // already derived with the current version
	Sections int
	ByLevel  map[int]int
	Contains int
}

// newStats returns empty Stats whose ByLevel can be counted into.
func newStats() OutlineStats {
	return OutlineStats{ByLevel: map[int]int{}}
}

// process derives the sections of docs. Documents whose blob is already derived
// with the current Version are skipped unless force is set.
func (x *outliner) process(ctx context.Context, docs []Doc, force bool) (OutlineStats, error) {
	st := newStats()
	type parsed struct {
		doc Doc
		g   *parser.OutlineGrammar
		out *parser.OutlineDoc
	}
	var todo []parsed
	texts := map[string]string{} // blob -> text, kept for the entity step
	// Phase 1: parse (no catalog access besides the skip test).
	for _, d := range docs {
		g := x.Engine.OutlineOrPlain(d.Path) // a file no grammar claims is free text
		if !force {
			skip := false
			if err := x.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
				b, err := tx.GetBlob(x.WS.RootID, d.Blob)
				if errors.Is(err, catalog.ErrNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				skip = b.Derived["outline"] == OutlineVersion && x.Publisher.Has(ctx, x.WS.RootID, d.Blob)
				return nil
			}); err != nil {
				return st, fmt.Errorf("outline: %s: %w", d.Path, err)
			}
			if skip {
				st.Skipped++
				continue
			}
		}
		var data []byte
		var err error
		if x.Read != nil {
			data, err = x.Read(ctx, d)
		} else {
			data, err = x.WS.Blobs.Get(ctx, d.Blob)
		}
		if err != nil {
			return st, fmt.Errorf("outline: %s: %w", d.Path, err)
		}
		if g.Plain && !ents.LooksText(data) {
			continue // a binary in a folder read as knowledge: it has no atoms
		}
		s := string(data)
		todo = append(todo, parsed{d, g, g.ParseOutline(s)})
		texts[d.Blob] = s
	}

	// blocks runs fn for every document, in transactions of at least blockPuts link
	// puts with the documents sorted by hash (so the keys of a block are ascending):
	// the catalog has one writer, and a single transaction for a whole corpus would
	// make every other writer (a journal append, an edit) wait for all of it.
	sort.Slice(todo, func(i, j int) bool { return todo[i].doc.Blob < todo[j].doc.Blob })
	blocks := func(fn func(tx *catalog.Tx, p parsed) error) error {
		for start := 0; start < len(todo); {
			end, w := start, 0
			for end < len(todo) && w < blockPuts {
				w += 2 * len(todo[end].out.Sections)
				end++
			}
			if err := x.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
				for _, p := range todo[start:end] {
					if err := fn(tx, p); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			start = end
		}
		return nil
	}

	// Phase 2: structure.
	err := blocks(func(tx *catalog.Tx, p parsed) error {
		var defs, cons []catalog.Link
		for _, s := range p.out.Sections {
			at := map[string]string{"level": strconv.Itoa(s.Level), "title": s.Title}
			if s.Parent >= 0 {
				at["parent"] = secID(s.Parent)
			}
			defs = append(defs, catalog.Link{SrcStart: s.Start, SrcEnd: s.End, Dst: secID(s.ID), DstKind: "section",
				Resolved: true, Attrs: at})
			parentSrc, ps, pe := "", 0, len(p.out.Sections)
			if s.Parent >= 0 {
				par := p.out.Sections[s.Parent]
				parentSrc, ps, pe = secID(s.Parent), par.Start, par.End
			} else {
				pe = 0
			}
			cons = append(cons, catalog.Link{SrcID: parentSrc, SrcStart: ps, SrcEnd: pe, Dst: secID(s.ID), DstKind: "section", Resolved: true})
			st.Sections++
			st.ByLevel[s.Level]++
		}
		st.Contains += len(cons)
		if err := tx.ReplaceLinks(x.WS.RootID, "defines", p.doc.Blob, defs); err != nil {
			return err
		}
		if err := tx.ReplaceLinks(x.WS.RootID, "contains", p.doc.Blob, cons); err != nil {
			return err
		}
		b, err := tx.GetBlob(x.WS.RootID, p.doc.Blob)
		if errors.Is(err, catalog.ErrNotFound) {
			b, err = catalog.BlobRow{Root: x.WS.RootID, Hash: p.doc.Blob}, nil
		}
		if err != nil {
			return err
		}
		if b.Derived == nil {
			b.Derived = map[string]string{}
		}
		b.Derived["path"] = p.doc.Path
		b.Derived["outline"] = OutlineVersion
		if err := tx.PutBlob(b); err != nil {
			return err
		}
		st.Docs++
		return nil
	})
	if err != nil {
		return st, fmt.Errorf("outline: write the structure: %w", err)
	}

	if len(todo) > 0 {
		eds := make([]EntityDoc, len(todo))
		for i, p := range todo {
			data := texts[p.doc.Blob]
			eds[i] = EntityDoc{Doc: p.doc, Ents: ents.FromOutline(p.g, data, p.out)}
		}
		if err := x.Publisher.PublishEntities(ctx, x.WS.RootID, eds); err != nil {
			return st, fmt.Errorf("outline: publish entities: %w", err)
		}
	}
	return st, nil
}

// secID is the link destination of the section with the number n of its document.
func secID(n int) string { return "s" + strconv.Itoa(n) }
