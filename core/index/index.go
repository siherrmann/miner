// Package index is the one indexing run of the miner (`miner-cli index`): the
// folder is walked and hashed once, the catalog and the symbol index are brought
// up to date, and the knowledge layers are derived up to the density level of
// each folder (plans/lazy-query-time-graph.md section 10):
//
//	struct  catalog, grammar entities, code edges, co-occurrence, communities, BM25 and exact channel of the retrieval index (no model)
//	ents    + entities of running text, as far as they were handed in (core/feed.CreateEntity)
//	embed   + the retrieval index holds the folder's atoms; their vectors are the ones handed in (core/feed.CreateVector)
//
// Next to the levels, a run keeps the cloud of the curve selection (core/recall) of the signature and scope the application configured
// (recall.UpdateRecall): built once the rows of every atom of the scope and the background rows are handed in, built again when they changed.
//
// The miner runs no model: a run uses the entities and vectors the caller has stored in the workspace and reports which atoms are still open (Report.Graph.Pub.OpenAtoms,
// Report.Embed.Open; feed.ListEntity / feed.ListVector list them). The application (the coder's core/retrieval) computes them with the model runner, stores them and runs again.
//
// Every result hangs on a blob hash and the pipeline version, which contains the
// level and the entity signature. A higher level computes (takes in) only what is
// missing; a lower level retracts what the higher ones derived; the state after
// any sequence of runs is the state a fresh run on the final folder, levels and
// stored entities and vectors would produce.
package index

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/core/retr"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/store"
)

// maxTextFile is the largest file of a code folder that is read as free text. A bigger one is
// data (a dump, a generated table), not something a person wrote; it would be thousands of atoms
// that crowd out the project. A folder read as knowledge has no such limit.
const maxTextFile = 1 << 20

// isTextFile reports whether the store file p is a text of a size worth reading: not empty, at
// most maxTextFile, and without a NUL byte in its head. The answer depends on the file alone, so
// a run decides the same for a file every time.
func isTextFile(ctx context.Context, st store.Store, p string) bool {
	e, err := st.Stat(ctx, p)
	if err != nil || e.Dir || e.Size == 0 || e.Size > maxTextFile {
		return false
	}
	r, err := st.Open(ctx, p)
	if err != nil {
		return false
	}
	defer r.Close() // read only: closing loses nothing
	head := make([]byte, 8000)
	n, err := io.ReadFull(r, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return false
	}
	return ents.LooksText(head[:n])
}

// Options of Run.
type Options struct {
	// Dir is the store path of the folder to index ("" = the project root of
	// Database's store, which is also the workspace's project store).
	Dir string
	// Database is the configured miner database (ignore rules, layout); the
	// caller holds the miner lock. SymbolExclude / ScanExclude are the file-level
	// exclude sets (see codeOptions).
	Database                   *db.DB
	SymbolExclude, ScanExclude *db.Gitignore
	// DefaultPipeline is used for folders that set none (the root's pipeline, else
	// code).
	DefaultPipeline string
	Force           bool
	Params          graph.Params
	NoCommunities   bool
}

// Report is what one run did.
type Report struct {
	Code CodeReport
	// Graph is the knowledge layer (documents, entities, counters, communities).
	Graph graph.Report
	// Embed is the retrieval index when it was (re)built this run.
	Embed        retr.BuildReport
	EmbedRan     bool
	EmbedCurrent bool // an index exists and its inputs did not change
	EmbedDropped bool // the index was retracted (no folder is at level embed any more)
	// Recall is the cloud of the curve selection of the configured signature (zero: nothing is configured). RecallPending says what it
	// waits for when it could not be built: rows of atoms or the background rows not handed in yet.
	Recall        recall.Report
	RecallPending string
	Levels        map[string]int
	Total         time.Duration
}

// Run indexes o.Dir into ws.
func Run(ctx context.Context, ws *knowledge.Workspace, o Options) (Report, error) {
	t0 := time.Now()
	var rep Report
	dir, err := store.Clean(o.Dir)
	if err != nil {
		return rep, err
	}
	levels, err := ws.Levels(ctx)
	if err != nil {
		return rep, err
	}
	folders := map[string]string{} // effective pipeline of a folder
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFolder})
		for _, e := range es {
			folders[e.Path] = e.PipelineEff
		}
		return err
	}); err != nil {
		return rep, err
	}
	pipelineOf := func(rel string) string {
		for p := catalog.Parent(rel); ; p = catalog.Parent(p) {
			if v := folders[p]; v != "" {
				return v
			}
			if p == "" {
				return o.DefaultPipeline
			}
		}
	}
	// docInCode: a text file that no code grammar reads, in a folder that is read as code (a README,
	// a config file, a note next to the source). The pipeline is per folder, but these files are as
	// much part of the project as the source: each is read as knowledge on its own (its entry
	// carries the pipeline), with the grammar of its type when there is one, else as free text.
	docInCode := func(rel string) bool {
		if pipelineOf(rel) != catalog.PipelineCode || o.Database.Supports(rel) {
			return false
		}
		return isTextFile(ctx, ws.Project, path.Join(dir, rel))
	}
	rep.Code, err = indexCode(ctx, o.Database, ws, codeOptions{
		Dir: dir, SymbolExclude: o.SymbolExclude, ScanExclude: o.ScanExclude,
		DefaultPipeline: o.DefaultPipeline, Force: o.Force,
		Accept: func(rel string) bool {
			if b := catalog.Base(rel); b == seal.ManifestName || strings.HasPrefix(b, ".miner") {
				return false // the manifest is a view of the catalog, not content
			}
			return pipelineOf(rel) != catalog.PipelineCode || o.Database.Supports(rel) || docInCode(rel)
		},
		CopyBlob:    func(rel string) bool { return pipelineOf(rel) == catalog.PipelineKnowledge || docInCode(rel) },
		JournalPath: func(rel string) bool { return pipelineOf(rel) != catalog.PipelineCode || docInCode(rel) },
		OwnPipeline: func(rel string) string {
			if docInCode(rel) {
				return catalog.PipelineKnowledge
			}
			return ""
		},
	})
	if err != nil {
		return rep, err
	}

	rep.Graph, err = graph.Build(ctx, ws, graph.Options{
		Dir: dir, Engine: o.Database.Engine(), Level: levels.Of,
		Params: o.Params, NoCommunities: o.NoCommunities,
	})
	if err != nil {
		return rep, err
	}
	rep.Levels = rep.Graph.Levels

	// embed: the retrieval index holds the documents of the folders at level embed
	bl, err := feed.BlobLevels(ctx, ws, levels.Of)
	if err != nil {
		return rep, err
	}
	embed := map[string]bool{}
	for h, l := range bl {
		if l == catalog.LevelEmbed {
			embed[h] = true
		}
	}
	switch {
	case len(embed) == 0:
		if retr.Exists(ctx, ws) {
			retr.Drop(ctx, ws)
			rep.EmbedDropped = true
		}
		if _, err := feed.DeleteVector(ctx, ws, nil); err != nil { // the vectors are derived data of level embed: they go with it
			return rep, err
		}
	default:
		cur, err := retr.Current(ctx, ws, embed)
		if err != nil {
			return rep, err
		}
		if cur {
			rep.EmbedCurrent = true
			break
		}
		if rep.Embed, err = retr.Build(ctx, ws, retr.BuildOptions{Dir: dir, Blobs: embed}); err != nil {
			return rep, err
		}
		rep.EmbedRan = true
	}
	if rep.Recall, rep.RecallPending, err = recallCloud(ctx, ws); err != nil {
		return rep, err
	}
	rep.Total = time.Since(t0)
	return rep, nil
}

// recallCloud builds the cloud of the configured signature and scope when its inputs changed. What the cloud still waits for is not an error
// of the run: it is reported (pending), and the application hands it in.
func recallCloud(ctx context.Context, ws *knowledge.Workspace) (recall.Report, string, error) {
	cfg, _, ok, err := recall.GetRecall(ctx, ws)
	if err != nil || !ok {
		return recall.Report{}, "", err
	}
	rep, err := recall.Build(ctx, ws, cfg.Sig, cfg.Scope)
	var missing *feed.MissingRowsError
	switch {
	case errors.As(err, &missing):
		return rep, fmt.Sprintf("%d of %d atoms have no rows (feed.ListRow with Pending, CreateRow)", missing.Missing, missing.Total), nil
	case errors.Is(err, recall.ErrNoBackground):
		return rep, "the rows of the background question (recall.GetBackground, CreateBackground)", nil
	}
	return rep, "", err
}
