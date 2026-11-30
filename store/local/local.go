// Package local is the store.Store of a folder on disk. Every access goes
// through an os.Root, so no path, ".." and symbolic links included, reaches
// anything outside the folder. List does not show links at all, so a walk of
// the store never goes through one.
package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/siherrmann/miner/store"
)

// tmpPrefix marks the temporary files Write, WriteFrom and Create fill
// before they put them in place; List never shows them.
const tmpPrefix = ".store-tmp-"

// dirMode and fileMode are the modes of the folders and files the store
// creates, before the umask: the usual modes of a project's folders and
// source files, which other tools and users of the machine read like any
// other checkout. A file that is replaced keeps the mode it had (keepMode).
const (
	dirMode  = 0o755
	fileMode = 0o644
)

// Store is a store.Store backed by a folder on disk.
type Store struct {
	root *os.Root
}

var _ store.Store = (*Store)(nil)

// New opens the folder dir as a store, creating it when it is missing. The
// caller closes the store.
func New(dir string) (*Store, error) {
	// #nosec G301 -- project folders: enterable and readable like any other checkout (dirMode).
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("local: create %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("local: open %s: %w", dir, err)
	}
	return &Store{root: root}, nil
}

// Close releases the folder.
func (s *Store) Close() error {
	if err := s.root.Close(); err != nil {
		return fmt.Errorf("local: close: %w", err)
	}
	return nil
}

// name is the name of the store path p inside the root.
func name(p string) string {
	if p == "" {
		return "."
	}
	return filepath.FromSlash(p)
}

// notExist maps an OS "does not exist" (including a file used as a folder)
// to store.ErrNotFound.
func notExist(err error, p string) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return fmt.Errorf("%w: %s", store.ErrNotFound, p)
	}
	return fmt.Errorf("local: %s: %w", p, err)
}

// entry describes the file or folder at p. The version of a file is its size
// and modification time: Write and WriteFrom put a new file in place, so both
// change with every write, and nothing has to read the file for it.
func entry(p string, fi fs.FileInfo) store.Entry {
	e := store.Entry{Path: p, Dir: fi.IsDir(), ModTime: fi.ModTime()}
	if e.Dir {
		return e
	}
	e.Size = fi.Size()
	e.Version = strconv.FormatInt(e.Size, 16) + "-" + strconv.FormatInt(e.ModTime.UnixNano(), 16)
	return e
}

// isLink reports whether fi (from Lstat) is a symbolic link or, on Windows, a
// junction or other mount point (which Go reports as irregular).
func isLink(fi fs.FileInfo) bool { return fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// List implements store.Store.
func (s *Store) List(ctx context.Context, dir string, recursive bool) ([]store.Entry, error) {
	dir, err := store.Clean(dir)
	if err != nil {
		return nil, err
	}
	fi, err := s.root.Stat(name(dir))
	if err != nil {
		return nil, notExist(err, dir)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%w: %s is a file, not a folder", store.ErrNotFound, dir)
	}
	out := []store.Entry{}
	if err := s.walk(ctx, dir, recursive, &out); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// walk appends the entries of dir to out, below it too when recursive.
func (s *Store) walk(ctx context.Context, dir string, recursive bool, out *[]store.Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := s.root.Open(name(dir))
	if err != nil {
		return notExist(err, dir)
	}
	des, err := f.ReadDir(-1)
	cerr := f.Close()
	if err != nil {
		return notExist(err, dir)
	}
	if cerr != nil {
		return fmt.Errorf("local: list %s: %w", dir, cerr)
	}
	for _, de := range des {
		if strings.HasPrefix(de.Name(), tmpPrefix) {
			continue
		}
		p := path.Join(dir, de.Name())
		// Lstat rather than de.Info(): on Windows the directory listing caches
		// times and sizes, and List must agree with Stat.
		fi, err := s.root.Lstat(name(p))
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed meanwhile
		}
		if err != nil {
			return fmt.Errorf("local: list %s: %w", p, err)
		}
		// A link is not an entry: whatever it points at, inside the folder or
		// out of it, a walk of the store never reaches anything through it.
		if isLink(fi) {
			continue
		}
		e := entry(p, fi)
		*out = append(*out, e)
		if recursive && e.Dir {
			if err := s.walk(ctx, p, true, out); err != nil {
				return err
			}
		}
	}
	return nil
}

// Stat implements store.Store.
func (s *Store) Stat(ctx context.Context, p string) (store.Entry, error) {
	p, err := store.Clean(p)
	if err != nil {
		return store.Entry{}, err
	}
	if p == "" {
		return store.Entry{Dir: true}, nil
	}
	fi, err := s.root.Stat(name(p))
	if err != nil {
		return store.Entry{}, notExist(err, p)
	}
	return entry(p, fi), nil
}

// Read implements store.Store.
func (s *Store) Read(ctx context.Context, p string) ([]byte, error) {
	r, err := s.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("local: read %s: %w", p, err)
	}
	return data, nil
}

// Open implements store.Store; the reader is the open file.
func (s *Store) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	p, err := store.CleanFile(p)
	if err != nil {
		return nil, err
	}
	f, err := s.root.Open(name(p))
	if err != nil {
		return nil, notExist(err, p)
	}
	fi, err := f.Stat()
	if err == nil && fi.IsDir() {
		err = fmt.Errorf("%w: %s is a folder", store.ErrNotFound, p)
	}
	if err != nil {
		_ = f.Close() // read only: nothing is lost
		return nil, err
	}
	return f, nil
}

// Write implements store.Store.
func (s *Store) Write(ctx context.Context, p string, data []byte) error {
	return s.WriteFrom(ctx, p, bytes.NewReader(data))
}

// WriteFrom implements store.Store. The bytes go to a synced temporary file
// next to the target that is renamed over it, so readers, and the folder
// after a crash, never hold a part of the file.
func (s *Store) WriteFrom(ctx context.Context, p string, r io.Reader) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	mode, keep, err := s.keepMode(p)
	if err != nil {
		return err
	}
	tmp, err := s.temp(ctx, p, r, mode, keep)
	if err != nil {
		return err
	}
	if err := s.root.Rename(tmp, name(p)); err != nil {
		_ = s.root.Remove(tmp) // the write already failed; the leftover is hidden from List
		return fmt.Errorf("local: write %s: %w", p, err)
	}
	return nil
}

// Create implements store.Store. The bytes go to a synced temporary file
// that is hard linked to the target: the link is created only if the target
// does not exist, atomically, and the file is complete when it appears.
func (s *Store) Create(ctx context.Context, p string, data []byte) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	tmp, err := s.temp(ctx, p, bytes.NewReader(data), fileMode, false)
	if err != nil {
		return err
	}
	lerr := s.root.Link(tmp, name(p))
	rerr := s.root.Remove(tmp)
	if errors.Is(lerr, fs.ErrExist) {
		return fmt.Errorf("%w: %s", store.ErrExists, p)
	}
	if lerr != nil {
		return fmt.Errorf("local: create %s: %w", p, lerr)
	}
	if rerr != nil {
		return fmt.Errorf("local: create %s: remove the temporary file: %w", p, rerr)
	}
	return nil
}

// keepMode is the mode a write of p gives the file: the permission bits of the
// file it replaces (an executable script stays executable, a private file
// stays private), keep reporting that they must be set exactly, past the
// umask; or fileMode for a new file, under the umask like any created file.
func (s *Store) keepMode(p string) (mode fs.FileMode, keep bool, err error) {
	fi, err := s.root.Lstat(name(p))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fileMode, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("local: write %s: %w", p, err)
	case !fi.Mode().IsRegular():
		return fileMode, false, nil
	}
	return fi.Mode().Perm(), true, nil
}

// temp creates the parent folders of p and a synced temporary file in them
// holding the bytes of r, with mode (set exactly when keep, else under the
// umask), and returns its name in the root.
func (s *Store) temp(ctx context.Context, p string, r io.Reader, mode fs.FileMode, keep bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir := path.Dir(p)
	// #nosec G301 -- project folders: enterable and readable like any other checkout (dirMode).
	if err := s.root.MkdirAll(name(dir), dirMode); err != nil {
		return "", fmt.Errorf("local: write %s: %w", p, err)
	}
	tmp := name(path.Join(dir, tmpPrefix+rand.Text()))
	// #nosec G302 -- project files are source files: readable like any other checkout (fileMode), or the mode the replaced file had.
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", fmt.Errorf("local: write %s: %w", p, err)
	}
	if keep {
		err = f.Chmod(mode)
	}
	if err == nil {
		_, err = io.Copy(f, r)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = s.root.Remove(tmp) // the write already failed; the leftover is hidden from List
		return "", fmt.Errorf("local: write %s: %w", p, err)
	}
	return tmp, nil
}

// Delete implements store.Store.
func (s *Store) Delete(ctx context.Context, p string) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	if err := s.root.RemoveAll(name(p)); err != nil {
		return fmt.Errorf("local: delete %s: %w", p, err)
	}
	return nil
}

// Move implements store.Store.
func (s *Store) Move(ctx context.Context, from, to string) error {
	from, to, err := store.CleanMove(from, to)
	if err != nil {
		return err
	}
	if _, err := s.root.Lstat(name(from)); err != nil {
		return notExist(err, from)
	}
	if _, err := s.root.Lstat(name(to)); err == nil {
		return fmt.Errorf("%w: %s", store.ErrExists, to)
	}
	// #nosec G301 -- project folders: enterable and readable like any other checkout (dirMode).
	if err := s.root.MkdirAll(name(path.Dir(to)), dirMode); err != nil {
		return fmt.Errorf("local: move %s to %s: %w", from, to, err)
	}
	if err := s.root.Rename(name(from), name(to)); err != nil {
		return fmt.Errorf("local: move %s to %s: %w", from, to, err)
	}
	return nil
}

// MkdirAll implements store.Store.
func (s *Store) MkdirAll(ctx context.Context, p string) error {
	p, err := store.Clean(p)
	if err != nil {
		return err
	}
	// #nosec G301 -- project folders: enterable and readable like any other checkout (dirMode).
	if err := s.root.MkdirAll(name(p), dirMode); err != nil {
		return fmt.Errorf("local: mkdir %s: %w", p, err)
	}
	return nil
}
