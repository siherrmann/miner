// Package feed is the door through which the miner gets what only a model can produce, and the only one. The miner knows no model: it cuts the atoms (the paragraphs of a
// document, the declarations of a source file), stores and searches them. Their vectors (embeddings) and their entities come from outside -- from the model runner through
// the application (the coder), or from whatever you have -- and are handed in here:
//
//	Atoms             what the catalog holds as atoms (hash, text, place): the export, no model
//	ListVector    the atoms of the folders at level embed that have no vector yet (incremental: only what is missing)
//	ListEntity   the atoms of the folders at level ents and above that were read without entities
//	CreateVector        store vectors (signature and dimension of the embedder are kept and checked: a model change is an error, not a silent mix)
//	CreateEntity       store entity spans (the signature of the extractor is part of the cache key)
//
// The signature is the cache key: an embedder / extractor names everything that changes its answers (model, prefixes, labels, threshold) in one string, the index remembers it,
// and a vector or entity of another signature is never mixed in. `index` (core/index) uses whatever is stored here and reports what is still open; it never computes any.
//
// Types at this door are plain: strings, []float32, slices, small structs.
package feed

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/atomread"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// testMatcher matches the test file conventions of every language the miner parses.
var testMatcher = db.NewExcludeSet(true)

// IsTestFile reports whether the path follows a test file convention of any language the miner parses.
func IsTestFile(p string) bool { return testMatcher.Match(p, false) }

// ListAtom exports the atoms of the catalog, each content hash once (the first document that holds it), in path order. The units are the ones the retrieval index, the memory's
// text store and the memory head read (atomread.Docs: the chunks of a mention set, else its atoms). No model is involved.
func ListAtom(ctx context.Context, ws *knowledge.Workspace, o model.AtomFilter) ([]model.Atom, error) {
	var heads *knowledge.Heads
	if o.HeadOnly {
		var err error
		if heads, err = ws.Heads(ctx); err != nil {
			return nil, err
		}
	}
	prefix := strings.Trim(o.Prefix, "/")
	seen := map[string]bool{}
	docs, _, err := atomread.Docs(ctx, ws, func(e catalog.Entry) bool {
		switch {
		case prefix != "" && e.Path != prefix && !strings.HasPrefix(e.Path, prefix+"/"):
			return false
		case heads != nil && !heads.On(e.Path):
			return false
		case seen[e.Blob]:
			return false
		}
		seen[e.Blob] = true // a blob that two paths hold counts once
		return true
	})
	if err != nil {
		return nil, err
	}
	return refsOf(ctx, ws, docs, o.Dir, func(string) bool { return true }, o.After, o.Limit)
}

// refsOf reads the text of the atoms of docs that want accepts (each hash once), after the hash `after`, at most limit (0 = all).
func refsOf(ctx context.Context, ws *knowledge.Workspace, docs []atomread.Doc, dir string, want func(hash string) bool, after string, limit int) ([]model.Atom, error) {
	var out []model.Atom
	got := map[string]bool{}
	skipping := after != ""
	rd := &atomread.Reader{WS: ws}
	for _, d := range docs {
		var data []byte
		for _, a := range d.Atoms {
			if skipping {
				skipping = a.Hash != after
				got[a.Hash] = true
				continue
			}
			if got[a.Hash] || !want(a.Hash) {
				continue
			}
			got[a.Hash] = true
			if data == nil {
				var err error
				if data, err = rd.Bytes(ctx, dir, d); err != nil {
					return nil, err
				}
			}
			if a.End > len(data) {
				return nil, fmt.Errorf("feed: atom %s: span %d-%d is outside %s (%d bytes): the mention set is stale (run 'index')", a.Hash, a.Start, a.End, d.Path, len(data))
			}
			text := string(data[a.Start:a.End])
			out = append(out, model.Atom{Hash: a.Hash, Text: text, Path: d.Path, Line: 1 + strings.Count(string(data[:a.Start]), "\n"),
				Heading: atomread.HeadingAt(string(data), a.Start), Test: IsTestFile(d.Path)})
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
		rd.Forget(d.Blob)
	}
	return out, nil
}

// BlobLevels returns the density level of every blob of the pipelines that derive anything (knowledge, code): the highest level of the paths that hold it.
func BlobLevels(ctx context.Context, ws *knowledge.Workspace, level func(string) string) (map[string]string, error) {
	out := map[string]string{}
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.Blob == "" || (e.PipelineEff != catalog.PipelineKnowledge && e.PipelineEff != catalog.PipelineCode) {
				continue
			}
			l := level(e.Path)
			if catalog.LevelRank(l) < 0 {
				return fmt.Errorf("feed: %s: unknown level %q", e.Path, l)
			}
			if cur, ok := out[e.Blob]; !ok || catalog.LevelRank(l) > catalog.LevelRank(cur) {
				out[e.Blob] = l
			}
		}
		return nil
	})
	return out, err
}
