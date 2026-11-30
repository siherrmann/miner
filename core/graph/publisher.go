package graph

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
)

// openSuffix is appended to the pipeline version of a mention set that was published while some of its atoms had no entities yet (Publisher.Sig set, cache miss): such a set is
// never "current", the next run completes it again from the cache.
const openSuffix = "|open"

// PubStats is what a Publisher did, summed over its calls.
type PubStats struct {
	Docs        int
	Atoms       int
	UniqueAtoms int
	CacheHits   int // unique atoms the entity cache answered
	OpenAtoms   int // unique atoms without entities (listed for feed.ListEntity)
	Mentions    int // mentions stored (grammar + extractor)
	ModelSpans  int // spans of the cache that were looked at
	Dropped     int // spans not kept (no key, overlap with a grammar mention)
	CacheDur    time.Duration
	WriteDur    time.Duration
}

// Publisher is the real Publisher for entities: it completes the grammar
// entities of a document with the entities that were handed in from outside
// (core/feed: the cache of the extractor with signature Sig, keyed by atom
// hash), and stores the result as the mention set of the blob (keyed by blob
// hash, so it is shared by every path with the same bytes). The miner runs no
// model: an atom the cache has no entities for stays without them and is listed
// as open (feed.ListEntity); the set of a document with open atoms carries
// the version suffix OpenSuffix, so the next run completes it again from the
// cache. Sig "" means grammar entities only.
type Publisher struct {
	WS    *knowledge.Workspace
	Sig   string
	Stats PubStats
}

// version is the pipeline version stored with every complete mention set: the
// atomizer and key rules and the signature of the extractor (none: grammar
// entities only).
func (p *Publisher) version() string {
	if p.Sig == "" {
		return ents.Version + "|none"
	}
	return ents.Version + "|" + p.Sig
}

// cachePrefix keys the atom cache: the atomizer and the extractor.
func (p *Publisher) cachePrefix() string { return feed.CachePrefix(p.Sig) }

// Has implements Publisher: the blob has a mention set of exactly this
// publisher's version (the version row is read, not the set).
func (p *Publisher) Has(ctx context.Context, scope, blob string) bool {
	return p.stored(ctx, scope, blob) == p.version()
}

// PublishEntities implements Publisher.
func (p *Publisher) PublishEntities(ctx context.Context, scope string, docs []EntityDoc) error {
	if len(docs) == 0 {
		return nil
	}
	p.Stats.Docs += len(docs)
	spans := map[string][]feed.Span{} // atom hash -> spans (view offsets)
	for _, d := range docs {
		p.Stats.Atoms += len(d.Ents.Atoms)
	}
	open := make([]map[string]string, len(docs)) // per document: the atoms (hash -> view) without entities
	if p.Sig != "" {
		// unique atoms by hash
		var order []string
		seen := map[string]bool{}
		for _, d := range docs {
			for _, a := range d.Ents.Atoms {
				if !seen[a.Hash] {
					seen[a.Hash] = true
					order = append(order, a.Hash)
				}
			}
		}
		p.Stats.UniqueAtoms += len(order)
		t := time.Now()
		for start := 0; start < len(order); start += 2048 {
			end := min(start+2048, len(order))
			err := p.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
				found, err := feed.LookupSpans(tx, scope, p.Sig, order[start:end])
				for h, sp := range found {
					spans[h] = sp
				}
				return err
			})
			if err != nil {
				return err
			}
		}
		p.Stats.CacheHits += len(spans)
		p.Stats.CacheDur += time.Since(t)
		openSeen := map[string]bool{}
		for i, d := range docs {
			for _, a := range d.Ents.Atoms {
				if _, ok := spans[a.Hash]; ok {
					continue
				}
				if open[i] == nil {
					open[i] = map[string]string{}
				}
				open[i][a.Hash] = a.View
				if !openSeen[a.Hash] {
					openSeen[a.Hash] = true
					p.Stats.OpenAtoms++
				}
			}
		}
	}

	// mention sets
	t := time.Now()
	sets := make([]catalog.MentionSet, len(docs))
	for i, d := range docs {
		ms := catalog.MentionSet{Blob: d.Doc.Blob, Version: p.version(), Path: d.Doc.Path}
		if len(open[i]) > 0 {
			ms.Version += openSuffix
		}
		for _, a := range d.Ents.Atoms {
			ms.Atoms = append(ms.Atoms, catalog.AtomRef{Start: a.Start, End: a.End, Hash: a.Hash, Win: a.Window})
		}
		ms.Chunks, ms.Edges = d.Ents.Chunks, d.Ents.Edges
		ms.Mentions = append(ms.Mentions, d.Ents.Grammar...)
		if p.Sig != "" {
			ms.Mentions = append(ms.Mentions, p.modelMentions(d.Ents, spans)...)
		}
		sort.SliceStable(ms.Mentions, func(a, b int) bool {
			if ms.Mentions[a].Start != ms.Mentions[b].Start {
				return ms.Mentions[a].Start < ms.Mentions[b].Start
			}
			return ms.Mentions[a].Key < ms.Mentions[b].Key
		})
		p.Stats.Mentions += len(ms.Mentions)
		sets[i] = ms
	}
	err := p.WS.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		for i, d := range docs {
			if err := catalog.PutMentions(tx, scope, sets[i]); err != nil {
				return err
			}
			if err := catalog.PutMeta(tx, scope, metaVerPfx+d.Doc.Blob, sets[i].Version); err != nil {
				return err
			}
			if err := feed.StoreWanted(tx, scope, d.Doc.Blob, d.Doc.Path, open[i]); err != nil {
				return err
			}
		}
		return nil
	})
	p.Stats.WriteDur += time.Since(t)
	return err
}

// modelMentions turns the spans of the atoms of one document into mentions. A
// span is dropped when it yields no key or when it overlaps a grammar mention
// (the grammar is exact, the model is not: a heading the grammar read is not
// also a "concept"). No other rule judges what the model found; the threshold of
// the model is its configuration.
func (p *Publisher) modelMentions(d ents.Doc, spans map[string][]feed.Span) []catalog.Mention {
	var gram [][2]int
	for _, g := range d.Grammar {
		if g.Atom >= 0 {
			gram = append(gram, [2]int{g.Start, g.End})
		}
	}
	sort.Slice(gram, func(i, j int) bool { return gram[i][0] < gram[j][0] })
	overlaps := func(s, e int) bool {
		i := sort.Search(len(gram), func(i int) bool { return gram[i][1] > s })
		for ; i < len(gram) && gram[i][0] < e; i++ {
			lo, hi := max(s, gram[i][0]), min(e, gram[i][1])
			if 2*(hi-lo) >= e-s {
				return true
			}
		}
		return false
	}
	var out []catalog.Mention
	for _, a := range d.Atoms {
		for _, sp := range spans[a.Hash] {
			p.Stats.ModelSpans++
			if sp.Start < 0 || sp.End > len(a.View) || sp.Start >= sp.End || !utf8.ValidString(a.View[sp.Start:sp.End]) {
				p.Stats.Dropped++
				continue
			}
			raw := a.View[sp.Start:sp.End]
			s, e := sp.Start, sp.End
			for s < e && raw[s-sp.Start] == ' ' {
				s++
			}
			for e > s && raw[e-sp.Start-1] == ' ' {
				e--
			}
			raw = a.View[s:e]
			label := strings.ToLower(sp.Label)
			key := ents.ConceptKey(raw)
			if key == "" || overlaps(a.Start+s, a.Start+e) {
				p.Stats.Dropped++
				continue
			}
			out = append(out, catalog.Mention{Atom: a.K, Window: a.Window, Start: a.Start + s, End: a.Start + e,
				Key: key, Raw: raw, Typ: label, Score: sp.Score, Origin: catalog.OriginModel})
		}
	}
	return out
}
