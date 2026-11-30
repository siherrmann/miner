package miner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/index"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

// IndexReport is what one Index run did.
//
// Parameters:
//   - Nodes, Edges: the size of the symbol index after the run.
//   - Ignored: the folder names the walk left out; GitIgnore and MinerIgnore
//     whether .gitignore and .minerignore were honoured.
//   - Report: what the run derived (catalog, symbol index, graph, retrieval,
//     recall).
//   - Text: the report for a reader.
type IndexReport struct {
	Folder      string       `json:"folder"`
	Nodes       int          `json:"nodes"`
	Edges       int          `json:"edges"`
	Ignored     []string     `json:"ignored"`
	GitIgnore   bool         `json:"gitignore"`
	MinerIgnore bool         `json:"minerignore"`
	Report      index.Report `json:"report"`
	Text        string       `json:"-"`
}

// Index brings everything derived from idx.Folder up to date, incrementally:
// the catalog, the symbol index, the knowledge graph, the retrieval index and
// the cloud of the recall. The miner runs no model: what waits for a vector or
// for entities is reported, and after they are handed in (CreateVector,
// CreateEntity) the next Index takes them in. The lock is held for the run;
// emit (may be nil) gets the lines that say what is indexed before the run,
// never under the lock; the report of the run is the result (Text).
func (m *Miner) Index(ctx context.Context, idx *model.Index, emit func(line string)) (*IndexReport, error) {
	if err := model.Validate(idx, model.TagCreate); err != nil {
		return nil, err
	}
	say := func(s string) {
		if emit != nil {
			emit(s)
		}
	}
	database, err := db.New(m.grammars)
	if err != nil {
		return nil, err
	}
	database.Ignore = db.NewIgnoreSet(!idx.NoDefaultIgnore, idx.Ignore...)
	// The symbol index leaves test files out; the catalog scan reads them
	// (ExcludeTests: not), only junk like AppleDouble files never.
	symbolExclude := db.NewExcludeSet(!idx.NoDefaultIgnore, idx.Exclude...)
	scanExclude := db.NewExcludeSet(false, append(append([]string{}, db.DefaultJunkFilePatterns...), idx.Exclude...)...)
	if idx.ExcludeTests {
		scanExclude = symbolExclude
	}
	database.Exclude = symbolExclude
	// After Ignore is set: UseLayout adds the data folder to it.
	if err := database.UseLayout(ctx, m.layout); err != nil {
		return nil, err
	}
	database.UseGitignore, database.UseMinerignore = !idx.NoGitignore, !idx.NoMinerignore

	out := &IndexReport{Folder: idx.Folder, Ignored: database.Ignore.Names(), GitIgnore: database.UseGitignore, MinerIgnore: database.UseMinerignore}
	if out.Folder == "" {
		out.Folder = "."
	}
	say(fmt.Sprintf("Indexing %s...", out.Folder))
	// Saying what was left out is most of what makes an exclusion intuitive:
	// a file silently missing from an index looks exactly like one the parser
	// choked on.
	if len(out.Ignored) > 0 {
		say(fmt.Sprintf("Skipping %d folders: %s", len(out.Ignored), strings.Join(out.Ignored, ", ")))
	}
	if out.GitIgnore {
		say("Also honouring .gitignore")
	}
	if out.MinerIgnore {
		say("Also honouring .minerignore")
	}
	o := index.Options{
		Dir: idx.Folder, Database: database, SymbolExclude: symbolExclude, ScanExclude: scanExclude,
		DefaultPipeline: idx.Pipeline, Force: idx.Rehash, NoCommunities: idx.NoCommunities,
	}
	if out.Report, err = m.run(ctx, database, o); err != nil {
		return nil, err
	}
	// The graph this Miner loaded is older than the one the run saved, and the
	// first run writes the default blacklist.
	m.loaded = false
	if m.db.Blacklist, err = db.LoadBlacklistFor(ctx, m.layout); err != nil {
		return nil, fmt.Errorf("load the blacklist: %w", err)
	}
	out.Nodes, out.Edges = database.Size()
	var b strings.Builder
	fmt.Fprintf(&b, "Successfully saved %d nodes and %d edges to %s\n", out.Nodes, out.Edges, m.layout.Index())
	b.WriteString(out.Report.Text())
	out.Text = b.String()
	return out, nil
}

// run is one index run of o under the lock, with the workspace open; the
// mapping of the run's index and the workspace are released before the lock
// goes, so the catalog reaches the store while the run holds it.
func (m *Miner) run(ctx context.Context, database *db.DB, o index.Options) (rep index.Report, err error) {
	if err := database.Lock(ctx); err != nil {
		return rep, err
	}
	defer func() { err = errors.Join(err, database.Close(), database.Unlock(ctx)) }()
	ws, err := m.layout.OpenWorkspace(ctx)
	if err != nil {
		return rep, err
	}
	defer func() { err = errors.Join(err, ws.Close(ctx)) }()
	if o.DefaultPipeline == "" {
		var root catalog.Entry
		if err := ws.Cat.View(ctx, func(tx *catalog.Tx) (err error) {
			root, err = tx.GetEntry(ws.RootID, "")
			return err
		}); err != nil {
			return rep, err
		}
		if o.DefaultPipeline = root.PipelineEff; o.DefaultPipeline == "" {
			o.DefaultPipeline = catalog.PipelineCode
		}
	}
	if rep, err = index.Run(ctx, ws, o); err != nil {
		return rep, err
	}
	if err := db.WriteDefaultBlacklist(ctx, m.layout); err != nil {
		return rep, fmt.Errorf("seed the blacklist: %w", err)
	}
	return rep, nil
}
