package graph

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/parser"
)

// Options of Build.
type Options struct {
	// Dir is the folder of the project store whose files the catalog describes
	// (a store path, "" = the project root); blobs that are not in the blob
	// store (store=tree: code) are read from there.
	Dir    string
	Engine *parser.Engine
	// Level gives the density level of a path (the effective level of its
	// folder: catalog.LevelStruct, LevelEnts or LevelEmbed). A blob that several
	// paths share gets the highest of their levels. At LevelEnts and above the
	// blob's atoms are read by Model; at LevelStruct only the grammar speaks.
	Level func(path string) string
	// The entities of documents at LevelEnts and above are the ones handed in
	// from outside (core/feed, signature feed.GetEntity); atoms without
	// entities stay open and are reported (Report.Pub.OpenAtoms).
	Params Params
	// NoCommunities stops after the counters and the co-occurrence segment.
	NoCommunities bool
}

// Report is what Build did, with the time split the plan asks for.
type Report struct {
	Know         OutlineStats
	KnowDocs     int // outline documents (Markdown) in scope
	Completed    int // documents re-derived from their stored set to another level or model, without a parse
	Skipped      int // outline documents whose entities were current
	CodeDocs     int
	Derived      int            // documents whose entities were derived now (the others were current)
	Levels       map[string]int // documents (blobs) per density level
	Lowered      int            // documents whose model entities were retracted (level lowered)
	AtomsDropped int            // atom-cache rows removed because no document at LevelEnts needs them any more
	Pub          PubStats
	Sync         SyncReport
	Comm         CommReport
	CommRan      bool
	ParseDur     time.Duration // reading, parsing and atomizing the documents that changed
	CatalogDur   time.Duration // mention sets, atom cache, entity rows, state
	CSRDur       time.Duration // merging pairs and writing the segment
	LouvainDur   time.Duration // weights, Louvain, ID matching, partition file
	TotalDur     time.Duration
	FilesBytes   struct{ Segment, Partition int64 }
}

// docRef is one document of a Build: a blob with the first path that holds it
// and the highest level of the paths.
type docRef struct {
	path, blob string
	tree       bool
	level      string
	knowledge  bool
}

// Build brings the entity graph of ws up to date at the density levels of the
// folders: derives the entities of every document whose blob has no mention set
// of the right version (keyed by blob hash: nothing else is touched), re-derives
// documents whose level changed from their stored set (raising reads the model
// for what is missing, lowering retracts the model's entities and cache rows),
// then Sync (counters, pairs, segment) and the communities.
func Build(ctx context.Context, ws *knowledge.Workspace, o Options) (Report, error) {
	t0 := time.Now()
	var rep Report
	if o.Params == (Params{}) {
		o.Params = defaultParams()
	}
	if o.Level == nil {
		return rep, fmt.Errorf("graph: Options.Level is required")
	}
	before, err := loadState(ctx, ws)
	if err != nil {
		return rep, err
	}

	var entries []catalog.Entry
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		entries, err = tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
		return err
	}); err != nil {
		return rep, err
	}
	// one document per blob, at the highest level of the paths that hold it
	byBlob := map[string]*docRef{}
	var order []*docRef
	rep.Levels = map[string]int{}
	for _, e := range entries {
		if e.Blob == "" {
			continue
		}
		var isKnowledge bool
		switch e.PipelineEff {
		case catalog.PipelineKnowledge:
			isKnowledge = true // every file is read; one no grammar claims is free text (a binary has no atoms, see outliner.process)
		case catalog.PipelineCode:
			if !o.Engine.Supports(path.Ext(e.Path)) {
				continue
			}
		default:
			continue
		}
		l := o.Level(e.Path)
		if catalog.LevelRank(l) < 0 {
			return rep, fmt.Errorf("graph: %s: unknown level %q", e.Path, l)
		}
		if d, ok := byBlob[e.Blob]; ok {
			if catalog.LevelRank(l) > catalog.LevelRank(d.level) {
				d.level = l
			}
			continue
		}
		d := &docRef{path: e.Path, blob: e.Blob, tree: e.Attrs["store"] == "tree", level: l, knowledge: isKnowledge}
		byBlob[e.Blob] = d
		order = append(order, d)
	}
	var knowDocs, codeDocs []*docRef
	for _, d := range order {
		rep.Levels[d.level]++
		if d.knowledge {
			knowDocs = append(knowDocs, d)
		} else {
			codeDocs = append(codeDocs, d)
		}
	}
	rep.KnowDocs, rep.CodeDocs = len(knowDocs), len(codeDocs)

	sig, err := feed.GetEntity(ctx, ws)
	if err != nil {
		return rep, err
	}
	pubStruct := &Publisher{WS: ws}
	pubModel := &Publisher{WS: ws, Sig: sig}
	pubFor := func(level string) *Publisher {
		if catalog.LevelRank(level) >= catalog.LevelRank(catalog.LevelEnts) {
			return pubModel
		}
		return pubStruct
	}
	// The bytes of a document are read from the folder when the file there is still
	// the blob (the scan has just read it, so it is hot; a blob that was copied into
	// the store a moment ago is not -- on Windows reading it back costs 3 ms a file),
	// and from the store otherwise. Either way they are verified against the hash.
	read := func(ctx context.Context, d *docRef) ([]byte, error) {
		data, err := ws.ReadTree(ctx, o.Dir, d.path, d.blob)
		if err == nil || d.tree {
			return data, err
		}
		return ws.Blobs.Get(ctx, d.blob)
	}

	// --- derive
	tp := time.Now()
	// Outline documents. A document whose set has the right version and whose
	// structure is derived is current; one whose stored set was made by this
	// atomizer is re-derived from it (no parse); the others are
	// parsed (once: structure and grammar entities come from the same parse).
	type group struct {
		pub     *Publisher
		rederiv []Doc
		reparse []Doc
	}
	groups := map[*Publisher]*group{pubStruct: {pub: pubStruct}, pubModel: {pub: pubModel}}
	for _, d := range knowDocs {
		pub := pubFor(d.level)
		g := groups[pub]
		kd := Doc{Path: d.path, Blob: d.blob}
		switch {
		case pub.Has(ctx, ws.RootID, d.blob) && structureDone(ctx, ws, d.blob):
			rep.Skipped++
		case pub.rederivable(ctx, ws.RootID, d.blob) && structureDone(ctx, ws, d.blob):
			if pub.Sig == "" {
				rep.Lowered++
			}
			g.rederiv = append(g.rederiv, kd)
		default:
			g.reparse = append(g.reparse, kd)
		}
	}
	rd := func(ctx context.Context, d Doc) ([]byte, error) { return read(ctx, byBlob[d.Blob]) }
	for _, g := range []*group{groups[pubStruct], groups[pubModel]} {
		if len(g.rederiv) > 0 {
			if err := g.pub.complete(ctx, ws.RootID, g.rederiv, rd); err != nil {
				return rep, err
			}
			rep.Derived += len(g.rederiv)
			rep.Completed += len(g.rederiv)
		}
		if len(g.reparse) > 0 {
			ex := &outliner{Engine: o.Engine, WS: ws, Publisher: g.pub, Read: rd}
			st, err := ex.process(ctx, g.reparse, false)
			if err != nil {
				return rep, err
			}
			rep.Derived += st.Docs
			rep.Know = addKnow(rep.Know, st)
		}
	}
	// Code documents: the entities come from the file itself (cheap to parse).
	codeEds := map[*Publisher][]EntityDoc{}
	for _, d := range codeDocs {
		pub := pubFor(d.level)
		if pub.Has(ctx, ws.RootID, d.blob) {
			continue
		}
		if v := pub.stored(ctx, ws.RootID, d.blob); pub.Sig == "" && v != "" && pub.compatible(v) {
			rep.Lowered++
		}
		data, err := read(ctx, d)
		if err != nil {
			return rep, err
		}
		ed, err := ents.FromCode(o.Engine, d.path, string(data))
		if err != nil {
			return rep, fmt.Errorf("graph: %s: %w", d.path, err)
		}
		codeEds[pub] = append(codeEds[pub], EntityDoc{Doc: Doc{Path: d.path, Blob: d.blob}, Ents: ed})
	}
	for _, pub := range []*Publisher{pubStruct, pubModel} {
		if eds := codeEds[pub]; len(eds) > 0 {
			if err := pub.PublishEntities(ctx, ws.RootID, eds); err != nil {
				return rep, err
			}
			rep.Derived += len(eds)
		}
	}
	rep.Pub = addPub(pubStruct.Stats, pubModel.Stats)
	rep.ParseDur = time.Since(tp) - rep.Pub.CacheDur - rep.Pub.WriteDur

	// --- counters, pairs, segment
	rep.Sync, err = syncCounts(ctx, ws, o.Params)
	if err != nil {
		return rep, err
	}
	rep.CatalogDur = rep.Pub.CacheDur + rep.Pub.WriteDur + rep.Sync.CatalogDur + rep.Sync.ReadDur
	rep.CSRDur = rep.Sync.SegmentDur + rep.Sync.ContribDur

	// --- communities
	if !o.NoCommunities {
		if err := updateCommunities(ctx, ws, &rep, o.Params); err != nil {
			return rep, err
		}
	}
	// --- retract what the lowered levels derived (the model's cache rows)
	if rep.Lowered > 0 || rep.Levels[catalog.LevelEnts]+rep.Levels[catalog.LevelEmbed] == 0 {
		if rep.AtomsDropped, err = pubModel.pruneAtoms(ctx, ws.RootID); err != nil {
			return rep, err
		}
	}
	gc(ctx, ws, before)
	rep.TotalDur = time.Since(t0)
	return rep, nil
}

// addKnow sums the stats of two extractor runs.
func addKnow(a, b OutlineStats) OutlineStats {
	if a.ByLevel == nil {
		return b
	}
	a.Docs += b.Docs
	a.Skipped += b.Skipped
	a.Sections += b.Sections
	a.Contains += b.Contains
	for k, n := range b.ByLevel {
		a.ByLevel[k] += n
	}
	return a
}

// addPub sums the stats of two publishers.
func addPub(a, b PubStats) PubStats {
	a.Docs += b.Docs
	a.Atoms += b.Atoms
	a.UniqueAtoms += b.UniqueAtoms
	a.CacheHits += b.CacheHits
	a.OpenAtoms += b.OpenAtoms
	a.Mentions += b.Mentions
	a.ModelSpans += b.ModelSpans
	a.Dropped += b.Dropped
	a.CacheDur += b.CacheDur
	a.WriteDur += b.WriteDur
	return a
}

// pruneAtoms removes the atom-cache rows that no live mention set above level
// struct refers to: the model's answers are derived data of the levels ents and
// embed, and go with them. The rows of all models are looked at (a cache of
// another model signature is never read again).
func (p *Publisher) pruneAtoms(ctx context.Context, scope string) (int, error) {
	grammar := p.grammarVersion()
	keep := map[string]bool{}
	var blobs []string
	err := p.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		rows, err := tx.ScanRows(scope, catalog.TableMeta, catalog.RowFilter{Prefix: metaVerPfx})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if string(r.Val) != grammar {
				blobs = append(blobs, strings.TrimPrefix(r.Key, metaVerPfx))
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	pre := p.cachePrefix()
	for start := 0; start < len(blobs); start += 256 {
		end := min(start+256, len(blobs))
		err := p.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
			for _, h := range blobs[start:end] {
				ms, err := catalog.GetMentions(tx, scope, h)
				if err != nil {
					continue // set removed while we looked: nothing to keep
				}
				for _, a := range ms.Atoms {
					keep[pre+a.Hash] = true
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	n := 0
	err = p.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		after := ""
		var drop []string
		for {
			rows, err := tx.ScanRows(scope, catalog.TableAtom, catalog.RowFilter{After: after, Limit: 4096})
			if err != nil {
				return err
			}
			for _, r := range rows {
				if !keep[r.Key] && !feed.IsWanted(r.Key) {
					drop = append(drop, r.Key)
				}
			}
			if len(rows) < 4096 {
				break
			}
			after = rows[len(rows)-1].Key
		}
		for _, k := range drop {
			if err := tx.DeleteRow(scope, catalog.TableAtom, k); err != nil {
				return err
			}
		}
		n = len(drop)
		return nil
	})
	return n, err
}

// updateCommunities computes the partition when the segment is newer than it.
func updateCommunities(ctx context.Context, ws *knowledge.Workspace, rep *Report, p Params) error {
	st, err := loadState(ctx, ws)
	if err != nil {
		return err
	}
	if st.SegSeq == 0 || (st.PartSeg == st.SegSeq && st.Part != "") {
		return nil
	}
	seg, err := loadSegment(ctx, ws, st.Seg)
	if err != nil {
		return err
	}
	defer seg.close()
	var prev *Partition
	var prevSeg *Segment
	// a previous partition that cannot be read only costs the warm start
	if st.Part != "" {
		if prev, err = loadPartition(ctx, ws, st.Part); err != nil {
			prev = nil
		} else if prevSeg, err = loadSegment(ctx, ws, st.PartSegObj); err != nil {
			prev, prevSeg = nil, nil
		}
	}
	defer prevSeg.close()
	// The touched set describes the step from the previous segment to this one;
	// it is only usable when the partition belongs to exactly that segment.
	touched := rep.Sync.Touched
	if prev == nil || rep.Sync.Full || prev.SegSeq+1 != st.SegSeq {
		touched = nil
	}
	t := time.Now()
	part, crep, err := computeCommunities(ctx, seg, st.Windows, prev, prevSeg, touched, p)
	if err != nil {
		return err
	}
	part.SegSeq = st.SegSeq
	pdata := encodePartition(part)
	name, err := ws.Blobs.Put(ctx, pdata)
	if err != nil {
		return err
	}
	crep.Dur = time.Since(t)
	if err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		st.PartSeg, st.Part, st.PartSegObj, st.Fine, st.Coarse = st.SegSeq, name, st.Seg, crep.Fine, crep.Coarse
		return putState(tx, ws.RootID, st)
	}); err != nil {
		return err
	}
	rep.Comm, rep.CommRan = crep, true
	rep.LouvainDur = crep.Dur
	rep.FilesBytes.Partition = int64(len(pdata))
	rep.FilesBytes.Segment = int64(seg.bytes())
	return nil
}

// gc removes the objects the state before the run pointed at and the state now
// does not (older segments and partitions).
func gc(ctx context.Context, ws *knowledge.Workspace, before State) {
	st, err := loadState(ctx, ws)
	if err != nil {
		return
	}
	keep := map[string]bool{st.Seg: true, st.Part: true, st.PartSegObj: true}
	for _, h := range []string{before.Seg, before.Part, before.PartSegObj} {
		if h != "" && !keep[h] {
			dropObject(ctx, ws, h)
			keep[h] = true
		}
	}
}

// structureDone reports whether the sections of the blob are derived.
func structureDone(ctx context.Context, ws *knowledge.Workspace, blobHash string) bool {
	ok := false
	_ = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		b, err := tx.GetBlob(ws.RootID, blobHash)
		ok = err == nil && b.Derived["outline"] == OutlineVersion
		return nil
	})
	return ok
}
