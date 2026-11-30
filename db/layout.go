package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/cache"
)

// DefaultDataDir is the data folder of a Layout that names none.
const DefaultDataDir = ".miner"

// DefaultLockTimeout is how long Lock waits for another miner process to
// release the lock before giving up. Several agents editing one project at
// the same time are expected to queue here, one mutation at a time, so this
// is generous.
const DefaultLockTimeout = 60 * time.Second

// Layout says where miner keeps its own data: everything lives in one data
// folder of the project's store, next to the project's files (on disk or on
// S3 alike), and what needs a real file on disk runs on a copy in a local
// cache folder that is synced with the store (see store/cache).
//
// In the data folder (Dir, a store path):
//
//	index.mmap.data.<gen>             the symbol index data (cached: it is memory mapped)
//	index.gob.index                   the symbol index offsets
//	index.delta                       changes since the last full save of the index
//	lock                              the cross-process lock (store/lock)
//	blacklist, descriptors            the protected paths and the descriptors
//	knowledge/catalog.bolt            the catalog and journal (cached: bbolt)
//	knowledge/blobs/<ab>/<hash>       the content-addressed blobs
//	knowledge/rows/<sig>/             the token rows of core/feed (cached: memory mapped)
//
// In the cache folder (Cache, a local path) the cached files sit at the same
// place relative to it, plus knowledge/memhead (knowledge.Workspace.HeadDir), which
// is local only.
type Layout struct {
	// Store holds the project's files and the data folder. Whoever built the
	// layout opened it and closes it; nothing in db does.
	Store store.Store
	// Dir is the data folder, a store path ("" = DefaultDataDir).
	Dir string
	// Cache is the local cache folder of this project and data folder (see
	// DefaultCache).
	Cache string
	// LockTimeout is how long Lock waits for another holder (0 =
	// DefaultLockTimeout).
	LockTimeout time.Duration
}

// DefaultCache is the cache folder of the store named id (a URL such as
// file:///home/me/project or s3://bucket/prefix) and the data folder dataDir:
// a folder of its own below os.UserCacheDir()/miner, so two projects, or two
// data folders of one project, never share one.
func DefaultCache(id, dataDir string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("the user cache folder: %w", err)
	}
	sum := sha256.Sum256([]byte(id + "\x00" + dataDir))
	return filepath.Join(base, "miner", hex.EncodeToString(sum[:8])), nil
}

// check reports a layout that cannot work: no store, no cache, or a data
// folder outside the store or at its root.
func (l Layout) check() error {
	if l.Store == nil {
		return errors.New("layout: no store")
	}
	if l.Cache == "" {
		return errors.New("layout: no cache folder")
	}
	if _, err := store.CleanFile(l.data()); err != nil {
		return fmt.Errorf("layout: data folder %q: %w", l.Dir, err)
	}
	return nil
}

// data is the data folder as a store path; an unusable Dir is returned as
// given for check to refuse.
func (l Layout) data() string {
	if l.Dir == "" {
		return DefaultDataDir
	}
	d, err := store.Clean(l.Dir)
	if err != nil {
		return l.Dir
	}
	return d
}

// Data is the data folder, a store path.
func (l Layout) Data() string { return l.data() }

// Index is the store path prefix of the symbol index files
// (<prefix>.mmap.data.<gen>, <prefix>.gob.index, <prefix>.delta).
func (l Layout) Index() string { return path.Join(l.data(), "index") }

// Knowledge is the knowledge workspace folder, a store path.
func (l Layout) Knowledge() string { return path.Join(l.data(), "knowledge") }

// Lock is the store path of the cross-process lock file.
func (l Layout) Lock() string { return path.Join(l.data(), "lock") }

// Blacklist is the store path of the protected-paths file.
func (l Layout) Blacklist() string { return path.Join(l.data(), "blacklist") }

// Descriptors is the store path of the descriptor file (see descriptors.go).
func (l Layout) Descriptors() string { return path.Join(l.data(), "descriptors") }

// cache is the cache of the data folder, where the index files run.
func (l Layout) cache() (*cache.Cache, error) { return cache.New(l.Store, l.data(), l.Cache) }

// OpenWorkspace opens the knowledge workspace of the layout (knowledge.Open on
// Knowledge, with its catalog cached below Cache). The caller closes it.
func (l Layout) OpenWorkspace(ctx context.Context) (*knowledge.Workspace, error) {
	if err := l.check(); err != nil {
		return nil, err
	}
	return knowledge.Open(ctx, l.Store, l.Knowledge(), filepath.Join(l.Cache, "knowledge"))
}

// exists reports whether the store has a file at p.
func (l Layout) exists(ctx context.Context, p string) (bool, error) {
	if err := l.check(); err != nil {
		return false, err
	}
	_, err := l.Store.Stat(ctx, p)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// HistoryExists reports whether a journal exists yet, without creating one.
func (l Layout) HistoryExists(ctx context.Context) (bool, error) {
	return l.exists(ctx, path.Join(l.Knowledge(), catalog.FileName))
}

// Indexed reports whether this layout's code index has been built, by
// checking for the file SaveIndex/LoadIndex agree the index lives at. This is
// the one place that convention is spelled out -- callers that only want to
// know "is there an index here" (miner's own `status` command, and coder's
// EnsureIndex/openMinerDB) call this instead of re-deriving the ".gob.index"
// suffix themselves.
func (l Layout) Indexed(ctx context.Context) (bool, error) {
	return l.exists(ctx, l.Index()+".gob.index")
}

// ProtectedPattern is the blacklist pattern covering the data folder. An
// agent that can rewrite miner's own bookkeeping can rewrite its blacklist,
// its history and its index, so the data folder is protected by default.
func (l Layout) ProtectedPattern() string {
	return `(^|/)` + regexp.QuoteMeta(l.data()) + `(/|$)`
}

// topDir is the first element of the data folder, the folder name an index
// walk skips so miner's own data never ends up in miner's index.
func (l Layout) topDir() string { return strings.SplitN(l.data(), "/", 2)[0] }
