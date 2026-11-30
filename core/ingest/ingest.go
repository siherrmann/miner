// Package ingest is the public way to put your own atoms into a knowledge workspace, without a model, a folder or a file format of ours.
//
// An atom is a piece of text you cut yourself (a paragraph, a ticket comment, a table row, one fact). You hand over documents -- an Origin (the identity of the source in
// your system) and its atoms in reading order, optionally with metadata -- and a Scope (which collection they belong to). Ingest
//
//   - gives every atom the stable content hash of its text (Hash: equal texts have equal hashes, in every document and every run),
//   - stores the document as a file of the workspace under <scope>/<origin>.md (the atoms joined by blank lines, so every atom is a byte range of a blob and a hit can be shown
//     byte for byte) and writes its mention set -- the same catalog rows the folder index writes, through the same graph.Publisher.PublishEntities,
//   - is idempotent: a document whose atoms did not change is not touched; a changed one replaces its old version; Sync takes the documents of a scope that you no longer
//     have back (the hash difference), exactly.
//
// So everything that works on the catalog works on your atoms: the retrieval index (retr: BM25, and the vector search on the vectors you hand in), the entity graph and its
// communities (graph.Build), the memory head (feed.ListAtom with model.AtomFilter.HeadOnly), the search by meaning. The library needs no model: the vectors and entities of your own models come in with the atoms
// (Atom.Vector, Atom.Entities) or through core/feed; the miner computes neither (see miner/example/ownatoms).
//
// The folder index (`miner-cli index`) cuts atoms from files with the outline grammar and ends in the same PublishEntities; Ingest is the road for atoms that somebody else cut.
// Run graph.Build (or `miner-cli index`) after an ingest to bring counters and communities up to date; ingest itself only writes the documents and their atoms.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
)

// Atom is one unit of text.
type Atom struct {
	Text string
	// Vector is the embedding of the atom (optional), made by the embedder whose signature is Ingester.VectorSig. Stored through feed.CreateVector.
	Vector []float32
	// Entities are the entities of the atom (optional; a non-nil empty slice says: read, none found), found by the extractor whose signature is Ingester.EntitiesSig. The offsets
	// are byte offsets into the text of the atom without surrounding blanks (line breaks and tabs read as blanks). Stored through feed.CreateEntity.
	Entities []feed.Span
	// Meta is optional free metadata of the atom (kept in the catalog, returned by Atoms).
	Meta map[string]string
}

// Doc is one source with its atoms in reading order.
type Doc struct {
	// Origin identifies the source inside the scope and survives re-ingests ("tickets/4711", "wiki/Home"); slashes make folders. It must be a relative path without "..".
	Origin string
	Atoms  []Atom
	// Meta is optional free metadata of the source (title, url, author, ...).
	Meta map[string]string
}

// Report is what one Ingest, Remove or Sync did.
type Report struct {
	Docs      int // documents handed in
	Added     int // new origins
	Replaced  int // origins whose atoms or metadata changed
	Unchanged int // origins left alone
	Removed   int // origins taken back (Sync, Remove)
	AtomsNew  int // atom hashes that were not in the scope before
	AtomsGone int // atom hashes that left the scope with a replaced or removed document
	Skipped   int // empty atoms that were not stored
}

// Ingester writes atoms into a workspace.
type Ingester struct {
	WS *knowledge.Workspace
	// VectorSig / EntitiesSig are the signatures of the embedder / extractor that made Atom.Vector / Atom.Entities (required when atoms carry them, see core/feed). Vectors
	// of another signature than the one the workspace holds are an error (feed.ErrSigChanged).
	VectorSig, EntitiesSig string
}

// metaPrefix keys the bookkeeping row of every ingested document in the meta table: ingest/<catalog path>.
const metaPrefix = "ingest/"

// docPath is the catalog path of a document.
func docPath(scope, origin string) (string, error) {
	p := strings.Trim(scope, "/")
	o := strings.Trim(origin, "/")
	if o == "" {
		return "", fmt.Errorf("ingest: empty origin")
	}
	// knowledge.Clean resolves ".." against the root, so without this check an origin would land outside its scope.
	for _, seg := range strings.Split(filepath.ToSlash(o), "/") {
		if seg == ".." {
			return "", fmt.Errorf("ingest: origin %q leaves its scope", origin)
		}
	}
	if !strings.HasSuffix(strings.ToLower(o), ".md") {
		o += ".md" // the knowledge pipeline reads documents by their extension
	}
	if p != "" {
		o = p + "/" + o
	}
	c, err := knowledge.Clean(o)
	if err != nil || c == "" {
		return "", fmt.Errorf("ingest: origin %q is not a valid path", origin)
	}
	return c, nil
}

// metaRow is the bookkeeping of one ingested document: where it came from, its metadata and its atoms in order. It is what tells an unchanged re-ingest from a change.
type metaRow struct {
	Scope  string            `json:"scope"`
	Origin string            `json:"origin"`
	Meta   map[string]string `json:"meta,omitempty"`
	Atoms  []atomMeta        `json:"atoms"`
}

// atomMeta is one atom of a metaRow: its hash and its metadata.
type atomMeta struct {
	Hash string            `json:"h"`
	Meta map[string]string `json:"m,omitempty"`
}

// equalMeta reports whether two metadata maps hold the same pairs (nil and empty are equal).
func equalMeta(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// compose is the blob of a document: the atoms joined by a blank line, and the byte range of each.
func compose(d Doc) (data []byte, atoms []ents.Atom, rows []atomMeta, gv []given, skipped int) {
	var b strings.Builder
	for _, a := range d.Atoms {
		t := strings.TrimSpace(a.Text)
		if t == "" {
			skipped++
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		k := len(atoms)
		start := b.Len()
		b.WriteString(t)
		v := ents.ViewOf(t)
		h := ents.HashView(v)
		atoms = append(atoms, ents.Atom{K: k, Start: start, End: b.Len(), View: v, Hash: h, Window: ents.AtomWindow(k), Section: -1})
		rows = append(rows, atomMeta{Hash: h, Meta: a.Meta})
		gv = append(gv, given{hash: h, vec: a.Vector, spans: a.Entities})
	}
	return []byte(b.String()), atoms, rows, gv, skipped
}

// given are the vector and the entities that came with an atom.
type given struct {
	hash  string
	vec   []float32
	spans []feed.Span
}

// publisher publishes with the entities of the extractor in use (feed.GetEntity).
func (g *Ingester) publisher(ctx context.Context) (*graph.Publisher, error) {
	sig, err := feed.GetEntity(ctx, g.WS)
	return &graph.Publisher{WS: g.WS, Sig: sig}, err
}

// put hands the entities and vectors that came with the atoms to the feed, before the document is derived (so its mention set already holds the entities).
func (g *Ingester) put(ctx context.Context, gv []given) error {
	var hs []string
	var vs [][]float32
	var es []feed.AtomEntities
	seen := map[string]bool{}
	for _, a := range gv {
		if seen[a.hash] {
			continue
		}
		seen[a.hash] = true
		if a.vec != nil {
			hs, vs = append(hs, a.hash), append(vs, a.vec)
		}
		if a.spans != nil {
			es = append(es, feed.AtomEntities{Hash: a.hash, Spans: a.spans})
		}
	}
	if len(es) > 0 {
		if _, err := feed.CreateEntity(ctx, g.WS, g.EntitiesSig, es); err != nil {
			return fmt.Errorf("ingest: entities: %w", err)
		}
	}
	if len(hs) > 0 {
		if _, err := feed.CreateVector(ctx, g.WS, feed.VectorBatch{Sig: g.VectorSig, Hashes: hs, Vecs: vs}); err != nil {
			return fmt.Errorf("ingest: vectors: %w", err)
		}
	}
	return nil
}

// readMeta reads the bookkeeping row of the document at catalog path p (false: never ingested).
func (g *Ingester) readMeta(ctx context.Context, p string) (metaRow, bool, error) {
	var m metaRow
	var raw string
	if err := g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		raw, err = catalog.GetMeta(tx, g.WS.RootID, metaPrefix+p)
		return err
	}); err != nil {
		return m, false, err
	}
	if raw == "" {
		return m, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return m, false, fmt.Errorf("ingest: bookkeeping of %s: %w", p, err)
	}
	return m, true, nil
}

// hashSet is the set of atom hashes of a document (an atom text that occurs twice counts once).
func hashSet(rows []atomMeta) map[string]bool {
	s := make(map[string]bool, len(rows))
	for _, r := range rows {
		s[r.Hash] = true
	}
	return s
}

// scopeHashes are the atom hashes of all documents of a scope, with the number of documents holding each.
func (g *Ingester) scopeHashes(ctx context.Context, scope string) (map[string]int, error) {
	out := map[string]int{}
	rows, err := g.rows(ctx, scope)
	if err != nil {
		return nil, err
	}
	for _, m := range rows {
		for h := range hashSet(m.Atoms) {
			out[h]++
		}
	}
	return out, nil
}

// rows reads the bookkeeping rows of a scope (key: catalog path).
func (g *Ingester) rows(ctx context.Context, scope string) (map[string]metaRow, error) {
	prefix := strings.Trim(scope, "/")
	if prefix != "" {
		prefix += "/"
	}
	out := map[string]metaRow{}
	err := g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		rs, err := tx.ScanRows(g.WS.RootID, catalog.TableMeta, catalog.RowFilter{Prefix: metaPrefix + prefix})
		if err != nil {
			return err
		}
		for _, r := range rs {
			var m metaRow
			if json.Unmarshal(r.Val, &m) != nil || strings.Trim(m.Scope, "/") != strings.Trim(scope, "/") {
				continue
			}
			out[strings.TrimPrefix(r.Key, metaPrefix)] = m
		}
		return nil
	})
	return out, err
}

// CreateDoc stores the documents in the scope. A document of the same origin replaces the old one; an unchanged one (same atoms, same metadata) is not touched. The scope folder is
// a knowledge-pipeline folder (it is created and configured on first use).
func (g *Ingester) CreateDoc(ctx context.Context, scope string, docs ...Doc) (Report, error) {
	var rep Report
	if err := g.ensureScope(ctx, scope); err != nil {
		return rep, err
	}
	seen := map[string]bool{}
	for _, d := range docs {
		p, err := docPath(scope, d.Origin)
		if err != nil {
			return rep, err
		}
		if seen[p] {
			return rep, fmt.Errorf("ingest: origin %q given twice", d.Origin)
		}
		seen[p] = true
	}
	before, err := g.scopeHashes(ctx, scope)
	if err != nil {
		return rep, err
	}
	after := map[string]int{}
	for h, n := range before {
		after[h] = n
	}
	for _, d := range docs {
		rep.Docs++
		p, _ := docPath(scope, d.Origin)
		data, atoms, rows, gv, skipped := compose(d)
		rep.Skipped += skipped
		if len(atoms) == 0 {
			return rep, fmt.Errorf("ingest: %q has no non-empty atom (remove the document instead)", d.Origin)
		}
		if err := g.put(ctx, gv); err != nil {
			return rep, err
		}
		pub, err := g.publisher(ctx)
		if err != nil {
			return rep, err
		}
		old, had, err := g.readMeta(ctx, p)
		if err != nil {
			return rep, err
		}
		cur := metaRow{Scope: strings.Trim(scope, "/"), Origin: d.Origin, Meta: d.Meta, Atoms: rows}
		var entry catalog.Entry
		var haveEntry bool
		if err := g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
			e, gerr := tx.GetEntry(g.WS.RootID, p)
			if gerr != nil && !errors.Is(gerr, catalog.ErrNotFound) {
				return gerr
			}
			entry, haveEntry = e, gerr == nil
			return nil
		}); err != nil {
			return rep, err
		}
		if haveEntry && had && equalMeta(old.Meta, cur.Meta) && sameAtomMeta(old.Atoms, rows) && g.sameBlob(ctx, entry.Blob, data) && pub.Has(ctx, g.WS.RootID, entry.Blob) {
			if err := g.markIngested(ctx, p); err != nil { // a document ingested before the mark existed
				return rep, err
			}
			rep.Unchanged++
			continue
		}
		res, err := g.WS.Put(ctx, p, data, "")
		if err != nil {
			return rep, fmt.Errorf("ingest: %s: %w", d.Origin, err)
		}
		if err := g.markIngested(ctx, p); err != nil {
			return rep, err
		}
		if err := g.derive(ctx, p, res.Blob, atoms); err != nil {
			return rep, err
		}
		raw, _ := json.Marshal(cur)
		if err := g.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, g.WS.RootID, metaPrefix+p, string(raw)) }); err != nil {
			return rep, err
		}
		if had {
			rep.Replaced++
			for h := range hashSet(old.Atoms) {
				if after[h]--; after[h] <= 0 {
					delete(after, h)
				}
			}
		} else {
			rep.Added++
		}
		for h := range hashSet(rows) {
			after[h]++
		}
	}
	rep.AtomsNew, rep.AtomsGone = diffCounts(before, after)
	return rep, nil
}

// sameAtomMeta reports whether two documents have the same atoms with the same metadata in the same order.
func sameAtomMeta(a, b []atomMeta) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Hash != b[i].Hash || !equalMeta(a[i].Meta, b[i].Meta) {
			return false
		}
	}
	return true
}

// sameBlob reports whether the bytes hash to blob (the blob store is content addressed: putting identical bytes yields the same hash).
func (g *Ingester) sameBlob(ctx context.Context, blob string, data []byte) bool {
	h, err := g.WS.Blobs.Put(ctx, data)
	return err == nil && h == blob
}

// diffCounts counts the hashes that entered (in after, not in before) and left (in before, not in after) a scope.
func diffCounts(before, after map[string]int) (added, gone int) {
	for h := range after {
		if before[h] == 0 {
			added++
		}
	}
	for h := range before {
		if after[h] == 0 {
			gone++
		}
	}
	return
}

// derive writes the mention set of the document (through the same publisher the folder index uses) and marks the structure as derived, so that graph.Build keeps the atoms
// you gave and only completes them (entities of the model at higher levels).
func (g *Ingester) derive(ctx context.Context, p, blob string, atoms []ents.Atom) error {
	pub, err := g.publisher(ctx)
	if err != nil {
		return err
	}
	if err := pub.PublishEntities(ctx, g.WS.RootID, []graph.EntityDoc{{Doc: graph.Doc{Path: p, Blob: blob}, Ents: ents.Doc{Atoms: atoms}}}); err != nil {
		return err
	}
	return g.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		b, err := tx.GetBlob(g.WS.RootID, blob)
		if err != nil {
			b = catalog.BlobRow{Root: g.WS.RootID, Hash: blob}
		}
		if b.Derived == nil {
			b.Derived = map[string]string{}
		}
		b.Derived["path"], b.Derived["outline"] = p, graph.OutlineVersion
		return tx.PutBlob(b)
	})
}

// markIngested tells the folder scan (core/index) that the entry at p was handed in and is not a file
// of the working tree, so the next index run does not take it for a deleted file.
func (g *Ingester) markIngested(ctx context.Context, p string) error {
	return g.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		e, err := tx.GetEntry(g.WS.RootID, p)
		if err != nil || e.Attrs[catalog.AttrOrigin] == catalog.OriginIngest {
			return err
		}
		if e.Attrs == nil {
			e.Attrs = map[string]string{}
		}
		e.Attrs[catalog.AttrOrigin] = catalog.OriginIngest
		return tx.UpdateEntry(e)
	})
}

// ensureScope makes the scope folder a knowledge-pipeline folder, creating it on first use; a scope that already is one is not touched (no journal event).
func (g *Ingester) ensureScope(ctx context.Context, scope string) error {
	scope = strings.Trim(scope, "/")
	if scope == "" {
		return g.WS.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge})
	}
	var e catalog.Entry
	var ok bool
	if err := g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		var gerr error
		e, gerr = tx.GetEntry(g.WS.RootID, scope)
		if gerr != nil && !errors.Is(gerr, catalog.ErrNotFound) {
			return gerr
		}
		ok = gerr == nil
		return nil
	}); err != nil {
		return err
	}
	if ok && e.PipelineEff == catalog.PipelineKnowledge {
		return nil
	}
	return g.WS.UpdateAttrs(ctx, scope, knowledge.Attrs{Pipeline: catalog.PipelineKnowledge})
}

// ListDoc lists the origins ingested into the scope, sorted.
func (g *Ingester) ListDoc(ctx context.Context, scope string) ([]string, error) {
	rows, err := g.rows(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, m := range rows {
		out = append(out, m.Origin)
	}
	sort.Strings(out)
	return out, nil
}

// remove takes the origins out of the scope (the entries leave the catalog; what was derived from blobs nothing else uses is retracted by the next graph.Build).
// An origin that is not there is skipped.
func (g *Ingester) remove(ctx context.Context, scope string, origins ...string) (Report, error) {
	var rep Report
	before, err := g.scopeHashes(ctx, scope)
	if err != nil {
		return rep, err
	}
	after := map[string]int{}
	for h, n := range before {
		after[h] = n
	}
	for _, o := range origins {
		p, err := docPath(scope, o)
		if err != nil {
			return rep, err
		}
		m, ok, err := g.readMeta(ctx, p)
		if err != nil {
			return rep, err
		}
		if !ok {
			continue
		}
		if _, err := g.WS.Delete(ctx, p); err != nil && !errors.Is(err, catalog.ErrNotFound) {
			return rep, err
		}
		if err := g.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			_, derr := tx.DeleteRows(g.WS.RootID, catalog.TableMeta, metaPrefix+p)
			return derr
		}); err != nil {
			return rep, err
		}
		for h := range hashSet(m.Atoms) {
			if after[h]--; after[h] <= 0 {
				delete(after, h)
			}
		}
		rep.Removed++
	}
	_, rep.AtomsGone = diffCounts(before, after)
	return rep, nil
}

// UpdateDoc makes the scope hold exactly the documents of want: new and changed origins are ingested, origins that are no longer in want are removed. Run twice with the same want it
// does nothing the second time.
func (g *Ingester) UpdateDoc(ctx context.Context, scope string, want []Doc) (Report, error) {
	have, err := g.ListDoc(ctx, scope)
	if err != nil {
		return Report{}, err
	}
	keep := make(map[string]bool, len(want))
	for _, d := range want {
		keep[strings.Trim(d.Origin, "/")] = true
	}
	var drop []string
	for _, o := range have {
		if !keep[strings.Trim(o, "/")] {
			drop = append(drop, o)
		}
	}
	rep, err := g.CreateDoc(ctx, scope, want...)
	if err != nil {
		return rep, err
	}
	rm, err := g.remove(ctx, scope, drop...)
	rep.Removed += rm.Removed
	rep.AtomsGone += rm.AtomsGone
	return rep, err
}
