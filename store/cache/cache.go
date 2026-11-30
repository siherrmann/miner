// Package cache keeps local copies of files of a store.Store, for what needs a
// real file on disk: a memory map (the symbol index, the token rows) or bbolt
// (the catalog). The store holds the truth; the cache folder is always local
// and may be deleted at any time.
//
// The sync rule: Pull downloads a file only when its Version in the store
// differs from the one the cache recorded when it last pulled or pushed it,
// so an unchanged file costs one Stat. A local copy changed since then (a
// write that was not pushed yet) is kept as long as the store's copy did not
// change. Push uploads the local file and records the new Version. Both
// stream, so a file of any size passes through without being held in memory.
//
// Pull and Push of one file are consistent when the processes that write it
// hold the store's lock (store/lock), which the miner's writers do.
//
// Every local file is reached through an os.Root of the cache folder, so no
// path, ".." and symbolic links included, reaches anything outside it.
package cache

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/siherrmann/miner/store"
)

// versionSuffix names the file next to a local copy that records the Version
// of the store's copy at the last Pull or Push.
const versionSuffix = ".store-version"

// tmpPrefix marks a download that is not complete yet.
const tmpPrefix = ".cache-tmp-"

// Cache mirrors the files below the folder base of a store in the local
// folder dir: the store file base/rel is the local file dir/rel.
type Cache struct {
	st   store.Store
	base string
	dir  string
}

// New returns the cache of the store folder base in the local folder dir.
// Nothing is created before the first use.
func New(st store.Store, base, dir string) (*Cache, error) {
	base, err := store.Clean(base)
	if err != nil {
		return nil, err
	}
	return &Cache{st: st, base: base, dir: dir}, nil
}

// Dir is the local folder of the cache.
func (c *Cache) Dir() string { return c.dir }

// key is the store path of rel and name its local file, relative to Dir.
func (c *Cache) key(rel string) (key, name string, err error) {
	rel, err = store.CleanFile(rel)
	if err != nil {
		return "", "", err
	}
	return path.Join(c.base, rel), filepath.FromSlash(rel), nil
}

// Path is the local file of rel, whether it exists or not.
func (c *Cache) Path(rel string) (string, error) {
	_, name, err := c.key(rel)
	if err != nil {
		return "", err
	}
	return filepath.Join(c.dir, name), nil
}

// root opens the local folder, creating it when it is missing. The caller
// closes it; files opened through it stay open.
func (c *Cache) root() (*os.Root, error) {
	// The cache holds the project's own files and the miner's index of them:
	// readable by the user only.
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, fmt.Errorf("cache: %w", err)
	}
	r, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, fmt.Errorf("cache: %w", err)
	}
	return r, nil
}

// Open opens the local copy of rel for reading. The caller closes it.
func (c *Cache) Open(rel string) (*os.File, error) {
	_, name, err := c.key(rel)
	if err != nil {
		return nil, err
	}
	r, err := c.root()
	if err != nil {
		return nil, err
	}
	defer r.Close() // the file opened through it stays open
	f, err := r.Open(name)
	if err != nil {
		return nil, fmt.Errorf("cache: open %s: %w", rel, err)
	}
	return f, nil
}

// Create creates the local file of rel, or empties the one there, with its
// folders, open for reading and writing; Push uploads it. The caller closes it.
func (c *Cache) Create(rel string) (*os.File, error) {
	_, name, err := c.key(rel)
	if err != nil {
		return nil, err
	}
	r, err := c.root()
	if err != nil {
		return nil, err
	}
	defer r.Close() // the file opened through it stays open
	if err := r.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, fmt.Errorf("cache: create %s: %w", rel, err)
	}
	f, err := r.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cache: create %s: %w", rel, err)
	}
	return f, nil
}

// recorded is the Version written at the last Pull or Push of the local file
// name, "" when there is none.
func recorded(r *os.Root, name string) string {
	v, err := r.ReadFile(name + versionSuffix)
	if err != nil {
		return ""
	}
	return string(v)
}

// record writes the Version of the store's copy next to the local file name.
func record(r *os.Root, name, version string) error {
	if err := r.WriteFile(name+versionSuffix, []byte(version), 0o600); err != nil {
		return fmt.Errorf("cache: record the version of %s: %w", name, err)
	}
	return nil
}

// Pull makes the local file of rel the store's copy, downloading it only when
// the store's Version changed since the last Pull or Push, and reports
// whether the store has the file. A file the store does not have is removed
// locally too.
func (c *Cache) Pull(ctx context.Context, rel string) (bool, error) {
	key, name, err := c.key(rel)
	if err != nil {
		return false, err
	}
	r, err := c.root()
	if err != nil {
		return false, err
	}
	defer r.Close() // a folder handle: closing loses nothing
	e, err := c.st.Stat(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, remove(r, name)
	}
	if err != nil {
		return false, fmt.Errorf("cache: pull %s: %w", key, err)
	}
	if e.Dir {
		return false, fmt.Errorf("cache: pull %s: %w: a folder", key, store.ErrNotFound)
	}
	if _, err := r.Stat(name); err == nil && recorded(r, name) == e.Version {
		return true, nil
	}
	if err := c.download(ctx, r, key, name); err != nil {
		return false, err
	}
	return true, record(r, name, e.Version)
}

// download copies the store file key to the local file name through a
// temporary file that is renamed into place, so a reader of name never sees a
// part of it.
func (c *Cache) download(ctx context.Context, r *os.Root, key, name string) error {
	rc, err := c.st.Open(ctx, key)
	if err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	defer rc.Close() // read only: closing loses nothing
	dir := filepath.Dir(name)
	if err := r.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	tmp := filepath.Join(dir, tmpPrefix+rand.Text())
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	_, err = io.Copy(f, rc)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = r.Rename(tmp, name)
	}
	if err != nil {
		_ = r.Remove(tmp) // the download already failed; a leftover only takes space
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	return nil
}

// Push uploads the local file of rel to the store and records the Version the
// store gives it.
func (c *Cache) Push(ctx context.Context, rel string) error {
	key, name, err := c.key(rel)
	if err != nil {
		return err
	}
	r, err := c.root()
	if err != nil {
		return err
	}
	defer r.Close() // a folder handle: closing loses nothing
	f, err := r.Open(name)
	if err != nil {
		return fmt.Errorf("cache: push %s: %w", key, err)
	}
	defer f.Close() // read only: closing loses nothing
	if err := c.st.WriteFrom(ctx, key, f); err != nil {
		return fmt.Errorf("cache: push %s: %w", key, err)
	}
	e, err := c.st.Stat(ctx, key)
	if err != nil {
		return fmt.Errorf("cache: push %s: %w", key, err)
	}
	return record(r, name, e.Version)
}

// Remove deletes rel from the store and from the cache.
func (c *Cache) Remove(ctx context.Context, rel string) error {
	key, name, err := c.key(rel)
	if err != nil {
		return err
	}
	if err := c.st.Delete(ctx, key); err != nil {
		return fmt.Errorf("cache: remove %s: %w", key, err)
	}
	r, err := c.root()
	if err != nil {
		return err
	}
	defer r.Close() // a folder handle: closing loses nothing
	return remove(r, name)
}

// remove deletes the local copy name and its version record; a missing one is
// not an error.
func remove(r *os.Root, name string) error {
	for _, p := range []string{name, name + versionSuffix} {
		if err := r.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cache: remove %s: %w", p, err)
		}
	}
	return nil
}
