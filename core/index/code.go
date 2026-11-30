// indexCode makes `miner-cli index` incremental, and it is the only way
// the symbol index is built: the scan decides which files changed (size+version
// first, hash only then, same hash = nothing), and only those are purged and
// re-parsed. The change is written as a small delta file next to the published
// index (db/delta.go) instead of rewriting the index; the delta is compacted
// into a new index when it grows past a threshold. A full rebuild is only done
// when there is no usable index (first run, a different folder).

package index

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/store"
)

// parserVersion invalidates every stored signature when the parsers change.
const parserVersion = "code-v2"

// CodeReport describes one run.
type CodeReport struct {
	Full      bool   // the symbol index was rebuilt from scratch
	Reason    string // why it was full
	Scan      ScanResult
	Parsed    int
	Purged    int
	Moved     int
	Saved     bool // index or delta written
	Delta     bool // saved as a delta
	Compacted bool // the delta was full and a new index was written
	ScanDur   time.Duration
	ParseDur  time.Duration
	SaveDur   time.Duration
	Total     time.Duration
}

// indexSig is the signature of the symbol index of database built from the
// store folder dir: the parser version and the folder, so an index of another
// folder or of older parsers never counts as current. It is "" when there is
// no index, which forces a full run.
func indexSig(ctx context.Context, database *db.DB, dir string) (string, error) {
	ok, err := database.Layout.Indexed(ctx)
	if err != nil || !ok {
		return "", err
	}
	return parserVersion + "|" + dir, nil
}

// getSig reads the index signature the catalog was last brought up to date with ("" when none).
// The root entry always exists: knowledge.Open creates it and nothing deletes it.
func getSig(ctx context.Context, ws *knowledge.Workspace) (string, error) {
	sig := ""
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		e, err := tx.GetEntry(ws.RootID, "")
		if err != nil {
			return err
		}
		sig = e.Attrs["index_sig"]
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("index: read the index signature: %w", err)
	}
	return sig, nil
}

// setSig records in the root entry that the catalog matches the symbol index with signature sig.
func setSig(ctx context.Context, ws *knowledge.Workspace, sig string) error {
	return ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		e, err := tx.GetEntry(ws.RootID, "")
		if err != nil {
			return err
		}
		if e.Attrs == nil {
			e.Attrs = map[string]string{}
		}
		e.Attrs["index_sig"] = sig
		return tx.UpdateEntry(e)
	})
}

// codeOptions of indexCode.
type codeOptions struct {
	Dir string // store path of the folder to index ("" = the project root)
	// SymbolExclude is the file-level exclude set of the symbol index (default test
	// patterns plus --exclude); ScanExclude the one of the catalog scan (test
	// files are read by a knowledge workspace).
	SymbolExclude, ScanExclude *db.Gitignore
	// Accept, CopyBlob, JournalPath, DefaultPipeline configure the catalog scan
	// (see scanOptions).
	Accept          func(rel string) bool
	CopyBlob        func(rel string) bool
	JournalPath     func(rel string) bool
	OwnPipeline     func(rel string) string
	DefaultPipeline string
	Force           bool // rehash every file
}

// indexCode brings the symbol index and the catalog up to date with
// o.Dir in ONE walk and ONE hashing pass: the scan decides which files changed
// (size+version first, hash only then, same hash = nothing); the symbol index
// re-parses only the changed files it indexes. The scan result is returned so
// the caller can derive the knowledge layers from the same catalog state.
func indexCode(ctx context.Context, database *db.DB, ws *knowledge.Workspace, o codeOptions) (CodeReport, error) {
	t0 := time.Now()
	var rep CodeReport
	stored, err := getSig(ctx, ws)
	if err != nil {
		return rep, err
	}
	now, err := indexSig(ctx, database, o.Dir)
	if err != nil {
		return rep, err
	}
	switch {
	case now == "":
		rep.Full, rep.Reason = true, "no index yet"
	case stored != now:
		rep.Full, rep.Reason = true, "index does not match the catalog"
	}
	if !rep.Full {
		if err := database.LoadIndex(ctx); err != nil {
			rep.Full, rep.Reason = true, "index unusable: "+err.Error()
			database.ResetGraph()
		}
	}

	// The symbol index skips test files (an assertion calling the code it checks
	// is not a dependency); the catalog scan reads them. Two exclude sets, two
	// walks of the same folder (stat only), one hashing pass.
	walk := func(excl *db.Gitignore, fn func(rel string, e store.Entry) error) error {
		database.Exclude = excl
		return database.WalkFiles(ctx, o.Dir, func(e store.Entry) error {
			rel := e.Path
			if o.Dir != "" {
				rel = strings.TrimPrefix(rel, o.Dir+"/")
			}
			return fn(rel, e)
		})
	}
	relevant := map[string]bool{} // the files the symbol index holds
	if err := walk(o.SymbolExclude, func(rel string, _ store.Entry) error {
		if database.Supports(rel) {
			relevant[rel] = true
		}
		return nil
	}); err != nil {
		return rep, err
	}
	res, err := scanFolder(ctx, ws.Cat, scanOptions{
		Root: ws.RootID, Store: ws.Project, Dir: o.Dir,
		Walk:  func(fn func(rel string, e store.Entry) error) error { return walk(o.ScanExclude, fn) },
		Blobs: ws.Blobs, CopyBlob: o.CopyBlob, Accept: o.Accept, JournalPath: o.JournalPath, OwnPipeline: o.OwnPipeline,
		DefaultPipeline: o.DefaultPipeline, Actor: ws.Actor, Force: rep.Full || o.Force,
	})
	if err != nil {
		return rep, err
	}
	rep.Scan, rep.ScanDur = res, res.Duration

	full := func(rel string) string { return path.Join(o.Dir, rel) }
	t1 := time.Now()
	applied := 0 // symbol-index changes made (a changed test file is none)
	if rep.Full {
		database.Exclude = o.SymbolExclude
		if err := database.Index(ctx, o.Dir); err != nil {
			return rep, err
		}
		rep.Parsed = len(relevant)
	} else {
		for _, c := range res.Changes {
			switch c.Kind {
			case "delete":
				if database.Supports(c.Path) {
					err = database.ApplyFileChange(ctx, full(c.Path))
					rep.Purged++
					applied++
				}
			case "move":
				if database.Supports(c.From) {
					err = database.ApplyFileChange(ctx, full(c.From))
					applied++
				}
				if err == nil && relevant[c.Path] {
					err = database.ApplyFileChange(ctx, full(c.Path))
					applied++
				}
				rep.Moved++
			default:
				if relevant[c.Path] {
					err = database.ApplyFileChange(ctx, full(c.Path))
					rep.Parsed++
					applied++
				}
			}
			if err != nil {
				return rep, err
			}
		}
	}
	rep.ParseDur = time.Since(t1)
	if rep.Full || applied > 0 {
		t2 := time.Now()
		switch {
		case rep.Full:
			err = database.SaveIndex(ctx)
		default:
			if err = database.SaveDelta(ctx); errors.Is(err, db.ErrDeltaFull) {
				rep.Compacted = true
				err = database.SaveIndex(ctx)
			} else {
				rep.Delta = true
			}
		}
		if err != nil {
			return rep, err
		}
		rep.Saved, rep.SaveDur = true, time.Since(t2)
		sig, err := indexSig(ctx, database, o.Dir)
		if err != nil {
			return rep, err
		}
		if err := setSig(ctx, ws, sig); err != nil {
			return rep, err
		}
	}
	rep.Total = time.Since(t0)
	return rep, nil
}
