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
package cache

import (
	"context"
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
// Nothing is created before the first Pull.
func New(st store.Store, base, dir string) (*Cache, error) {
	base, err := store.Clean(base)
	if err != nil {
		return nil, err
	}
	return &Cache{st: st, base: base, dir: dir}, nil
}

// Dir is the local folder of the cache.
func (c *Cache) Dir() string { return c.dir }

// key is the store path of rel and local its local file.
func (c *Cache) key(rel string) (key, local string, err error) {
	rel, err = store.CleanFile(rel)
	if err != nil {
		return "", "", err
	}
	return path.Join(c.base, rel), filepath.Join(c.dir, filepath.FromSlash(rel)), nil
}

// Path is the local file of rel, whether it exists or not.
func (c *Cache) Path(rel string) (string, error) {
	_, local, err := c.key(rel)
	return local, err
}

// recorded is the Version written at the last Pull or Push of the local file,
// "" when there is none.
func recorded(local string) string {
	v, err := os.ReadFile(local + versionSuffix)
	if err != nil {
		return ""
	}
	return string(v)
}

// record writes the Version of the store's copy next to the local file.
func record(local, version string) error {
	if err := os.WriteFile(local+versionSuffix, []byte(version), 0o600); err != nil {
		return fmt.Errorf("cache: record the version of %s: %w", local, err)
	}
	return nil
}

// Pull makes the local file of rel the store's copy, downloading it only when
// the store's Version changed since the last Pull or Push, and reports
// whether the store has the file. A file the store does not have is removed
// locally too.
func (c *Cache) Pull(ctx context.Context, rel string) (bool, error) {
	key, local, err := c.key(rel)
	if err != nil {
		return false, err
	}
	e, err := c.st.Stat(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, remove(local)
	}
	if err != nil {
		return false, fmt.Errorf("cache: pull %s: %w", key, err)
	}
	if e.Dir {
		return false, fmt.Errorf("cache: pull %s: %w: a folder", key, store.ErrNotFound)
	}
	if _, err := os.Stat(local); err == nil && recorded(local) == e.Version {
		return true, nil
	}
	if err := c.download(ctx, key, local); err != nil {
		return false, err
	}
	return true, record(local, e.Version)
}

// download copies the store file key to local through a temporary file that
// is renamed into place, so a reader of local never sees a part of it.
func (c *Cache) download(ctx context.Context, key, local string) error {
	r, err := c.st.Open(ctx, key)
	if err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	defer r.Close() // read only: closing loses nothing
	dir := filepath.Dir(local)
	// The cache holds the project's own files and the miner's index of them:
	// readable by the user only.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	_, err = io.Copy(tmp, r)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), local)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) // the download already failed; a leftover only takes space
		return fmt.Errorf("cache: pull %s: %w", key, err)
	}
	return nil
}

// Push uploads the local file of rel to the store and records the Version the
// store gives it.
func (c *Cache) Push(ctx context.Context, rel string) error {
	key, local, err := c.key(rel)
	if err != nil {
		return err
	}
	f, err := os.Open(local)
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
	return record(local, e.Version)
}

// Remove deletes rel from the store and from the cache.
func (c *Cache) Remove(ctx context.Context, rel string) error {
	key, local, err := c.key(rel)
	if err != nil {
		return err
	}
	if err := c.st.Delete(ctx, key); err != nil {
		return fmt.Errorf("cache: remove %s: %w", key, err)
	}
	return remove(local)
}

// remove deletes a local copy and its version record; a missing one is not
// an error.
func remove(local string) error {
	for _, p := range []string{local, local + versionSuffix} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cache: remove %s: %w", p, err)
		}
	}
	return nil
}
