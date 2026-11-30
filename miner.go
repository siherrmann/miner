// Package miner is the library of the miner as one object: a project's
// symbol index, its history, its descriptors and its knowledge workspace
// behind the API interface, implemented by *Miner. Every method loads, locks
// and saves by itself; a caller opens a Miner with Open, calls it and closes
// it with Close.
package miner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	gwmodel "github.com/siherrmann/graphWriter/model"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// API is what the miner offers, by resource in the order Create, Update,
// Delete, Get, List, then the verbs of the resource.
type API interface {
	CreateFile(ctx context.Context, f *model.File) (*model.File, error)
	UpdateFile(ctx context.Context, f *model.File) (*model.File, error)
	DeleteFile(ctx context.Context, path string) error
	GetFile(ctx context.Context, path string) (*model.File, error)
	ListFile(ctx context.Context, filter model.FileFilter) ([]model.File, error)
	MoveFile(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error)
	CopyFile(ctx context.Context, src, dst string, opts model.CopyOptions) error

	CreateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error)
	UpdateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error)
	DeleteFolder(ctx context.Context, path string) error
	GetFolder(ctx context.Context, path string, opts model.FolderOptions) (*model.Folder, error)
	ListFolder(ctx context.Context, filter model.FolderFilter) ([]model.Folder, error)
	MoveFolder(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error)
	CopyFolder(ctx context.Context, src, dst string, opts model.CopyOptions) error

	CreateLine(ctx context.Context, l *model.Line) (*model.Line, error)
	UpdateLine(ctx context.Context, l *model.Line) (*model.Line, error)
	DeleteLine(ctx context.Context, path string, start, end int) error

	UpdateFunction(ctx context.Context, f *model.Function) (*model.Function, error)
	DeleteFunction(ctx context.Context, ref string) (*model.Node, error)
	GetFunction(ctx context.Context, ref string) (*model.Function, error)
	ListFunction(ctx context.Context) ([]string, error)
	MoveFunction(ctx context.Context, ref, file string, after int) (*model.Function, error)

	UpdateType(ctx context.Context, t *model.Type) (*model.Type, error)
	DeleteType(ctx context.Context, ref string) (*model.Node, error)
	GetType(ctx context.Context, ref string) (*model.Type, error)
	ListType(ctx context.Context) ([]string, error)
	MoveType(ctx context.Context, ref, file string, after int) (*model.Type, error)
	ListMethod(ctx context.Context, typeRef string) (*model.MethodList, error)

	ListCaller(ctx context.Context, ref string) (*model.CallerList, error)
	ListCallee(ctx context.Context, ref string) (*model.CalleeList, error)

	GetImplementation(ctx context.Context, iface, typeName string) (*model.Implementation, error)
	ListImplementation(ctx context.Context, iface string) (*model.Implementation, error)

	ListImport(ctx context.Context, file string) ([]model.Import, error)
	ListImporter(ctx context.Context, pkg string) ([]model.Importer, error)

	ListSymbol(ctx context.Context, file string) ([]model.Symbol, error)

	ListName(ctx context.Context, filter model.NameFilter) ([]string, error)

	ListVariable(ctx context.Context, filter model.VariableFilter) ([]*model.Node, error)
	ListUsage(ctx context.Context, variable, scope string) ([]int, error)

	UpdateComment(ctx context.Context, c *model.Comment) (*model.Comment, error)
	DeleteComment(ctx context.Context, scope string, opts model.CommentOptions) (*model.CommentsDeleted, error)

	CreateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error)
	UpdateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error)
	DeleteDescriptor(ctx context.Context, ref string) (int, error)
	GetDescriptor(ctx context.Context, ref string) (*model.Descriptor, error)
	ListDescriptor(ctx context.Context, filter model.DescriptorFilter) ([]model.Descriptor, error)

	CreateMarker(ctx context.Context, mk *model.Marker) (*model.Marker, error)
	DeleteMarker(ctx context.Context, name string) error
	GetMarker(ctx context.Context, name string) (*model.Marker, error)
	ListMarker(ctx context.Context) ([]model.Marker, error)
	RevertMarker(ctx context.Context, name string) ([]string, error)

	GetChange(ctx context.Context, seq int64) (*model.Change, error)
	ListChange(ctx context.Context, filter model.ChangeFilter) ([]model.Change, error)
	RevertChange(ctx context.Context, seq int64) (string, error)

	GetGraph(ctx context.Context, filter model.GraphFilter) (gwmodel.Graph, error)
	GetTree(ctx context.Context, filter model.TreeFilter) (gwmodel.Graph, error)

	GetBlacklist(ctx context.Context, path string) (*model.Blacklist, error)
	ListBlacklist(ctx context.Context) (*model.BlacklistPatterns, error)

	GetStatus(ctx context.Context) (*model.Status, error)

	ListDiagnostic(ctx context.Context) ([]model.Diagnostic, error)

	UpdateRecall(ctx context.Context, r *model.Recall) (*model.Recall, error)
	GetRecall(ctx context.Context) (*model.Recall, error)

	CreateBackground(ctx context.Context, b *model.Background) (*model.Background, error)
	GetBackground(ctx context.Context, sig string) (*model.Background, error)

	CreateRow(ctx context.Context, sig string, rows []model.Row) (int, error)
	ListRow(ctx context.Context, filter model.RowFilter) ([]model.RowAtom, error)
	OpenRow(ctx context.Context, filter model.RowFilter) (*feed.RowView, error)

	CreateVector(ctx context.Context, sig string, vectors []model.Vector) (int, error)
	DeleteVector(ctx context.Context, filter model.VectorFilter) (int, error)
	GetVector(ctx context.Context) (*model.VectorInfo, error)
	ListVector(ctx context.Context, filter model.VectorFilter) ([]model.Atom, error)

	CreateEntity(ctx context.Context, sig string, entities []model.Entity) (int, error)
	UpdateEntity(ctx context.Context, sig string) error
	GetEntity(ctx context.Context) (string, error)
	ListEntity(ctx context.Context, filter model.EntityFilter) ([]model.Atom, error)

	ListAtom(ctx context.Context, filter model.AtomFilter) ([]model.Atom, error)
	ListUnit(ctx context.Context, filter model.UnitFilter) ([]model.Unit, error)

	CreateDoc(ctx context.Context, d *model.Doc) (*ingest.Report, error)
	UpdateDoc(ctx context.Context, scope string, docs []model.Doc) (*ingest.Report, error)
	ListDoc(ctx context.Context, scope string) ([]string, error)

	Index(ctx context.Context, idx *model.Index, emit func(line string)) (*IndexReport, error)
	Search(ctx context.Context, s *model.Search) (*model.SearchResult, error)
	Replace(ctx context.Context, r *model.Replace) (*model.Replace, error)

	HeadDir() string
	Close(ctx context.Context) error
}

var _ API = (*Miner)(nil)

// Options say which project a Miner opens and where it keeps its data.
//
// Parameters:
//   - Store: the project's files (store/local or store/s3); the caller opened
//     it and closes it after Close.
//   - DataDir: the data folder in the store ("" = db.DefaultDataDir).
//   - CacheDir: the local folder of the files that need a real file on disk
//     (the index data, the catalog); db.DefaultCache names one per project.
//   - Grammars: the paths of custom .grammar files.
//   - LockTimeout: how long a mutation waits for another holder of the lock
//     (0 = db.DefaultLockTimeout).
type Options struct {
	Store       store.Store
	DataDir     string
	CacheDir    string
	Grammars    []string
	LockTimeout time.Duration
}

// DefaultCache is the local cache folder of the project the store id names
// (file://<folder> or s3://<endpoint>/<bucket>/<root>) with the data folder
// dataDir ("" = db.DefaultDataDir): one folder below the user cache folder
// per project and data folder, so two projects never share their copies.
func DefaultCache(id, dataDir string) (string, error) {
	return db.DefaultCache(id, db.Layout{Dir: dataDir}.Data())
}

// Miner is the miner of one project. It is not safe for concurrent use: a
// caller that calls it from several goroutines serializes the calls.
type Miner struct {
	layout   db.Layout
	grammars []string
	db       *db.DB
	// loaded says the graph of db is the index as it was saved last, by this
	// Miner or before Open.
	loaded bool
}

// Open opens the miner of the project in o.Store. Nothing is loaded yet: the
// index is loaded by the first method that needs it.
func Open(ctx context.Context, o Options) (*Miner, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("%w: no store", model.ErrInvalid)
	}
	layout := db.Layout{Store: o.Store, Dir: o.DataDir, Cache: o.CacheDir, LockTimeout: o.LockTimeout}
	database, err := db.New(o.Grammars)
	if err != nil {
		return nil, err
	}
	if err := database.UseLayout(ctx, layout); err != nil {
		return nil, err
	}
	blacklist, err := db.LoadBlacklistFor(ctx, layout)
	if err != nil {
		return nil, fmt.Errorf("load the blacklist: %w", err)
	}
	database.Blacklist = blacklist
	return &Miner{layout: layout, grammars: o.Grammars, db: database}, nil
}

// Close releases the mapping of the index. The store stays open: its opener
// closes it.
func (m *Miner) Close(ctx context.Context) error { return m.db.Close() }

// HeadDir is the local folder of the memory head of the project's knowledge
// workspace (knowledge.Workspace.HeadDir); the miner writes nothing there,
// modelrunner's knowledge/headsync does, driven by the application.
func (m *Miner) HeadDir() string {
	return filepath.Join(m.layout.Cache, "knowledge", knowledge.HeadDirName)
}

// graph returns the database with the index loaded: once, on the first call.
func (m *Miner) graph(ctx context.Context) (*db.DB, error) {
	if m.loaded {
		return m.db, nil
	}
	if err := m.db.LoadIndex(ctx); err != nil {
		return nil, fmt.Errorf("load the index (run index first): %w", err)
	}
	m.loaded = true
	return m.db, nil
}

// journal runs fn under the lock with the history open and the seals of the
// workspace guarding the database, without the index: for the changes that
// do not touch the graph (markers, folder attributes). The history is closed
// (its catalog pushed to the store) before the lock goes.
func (m *Miner) journal(ctx context.Context, fn func(d *db.DB) error) (err error) {
	if err := m.db.Lock(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.db.Unlock(ctx)) }()
	history, err := db.OpenHistory(ctx, m.layout)
	if err != nil {
		return fmt.Errorf("open the history: %w", err)
	}
	m.db.History, m.db.Seals = history, knowledge.NewGuard(history.Workspace())
	defer func() {
		m.db.History, m.db.Seals = nil, nil
		err = errors.Join(err, history.Close(ctx))
	}()
	return fn(m.db)
}

// mutate runs fn, a change of the project, under the lock: the index is
// loaded after the lock is taken (another process may have saved it
// meanwhile) and saved after fn, before the lock goes.
func (m *Miner) mutate(ctx context.Context, fn func(d *db.DB) error) error {
	return m.journal(ctx, func(d *db.DB) error {
		m.loaded = false
		if err := d.LoadIndex(ctx); err != nil {
			return fmt.Errorf("load the index (run index first): %w", err)
		}
		if err := fn(d); err != nil {
			return err
		}
		if err := d.SaveIndex(ctx); err != nil {
			return err
		}
		m.loaded = true
		return nil
	})
}

// workspace runs fn on the knowledge workspace without the lock, for reads.
func (m *Miner) workspace(ctx context.Context, fn func(ws *knowledge.Workspace) error) (err error) {
	ws, err := m.layout.OpenWorkspace(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, ws.Close(ctx)) }()
	return fn(ws)
}

// feed runs fn, a change of the knowledge workspace, under the lock.
func (m *Miner) feed(ctx context.Context, fn func(ws *knowledge.Workspace) error) error {
	return m.journal(ctx, func(d *db.DB) error { return fn(d.History.Workspace()) })
}
