// Package store is one interface for a folder of files addressed by path,
// whether the folder is a directory on disk (store/local) or a key prefix in
// an S3-compatible bucket (store/s3). A top folder holds files and
// subfolders, arbitrarily deep, and files are read, written, renamed and
// deleted by their path, so the miner works on S3 the way it works on a local
// folder.
//
// Paths are always slash-separated and relative to the store root; Clean
// normalises user input into that form, and every implementation runs every
// path argument through it.
package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// ErrNotFound is returned when a path (or the folder to list) does not exist.
var ErrNotFound = errors.New("store: not found")

// ErrBadPath is returned for a path that leaves the store root, is absolute,
// or names the root where a file or a movable entry is required.
var ErrBadPath = errors.New("store: bad path")

// ErrExists is returned by Move when the destination already exists and by
// Create when the file already exists.
var ErrExists = errors.New("store: already exists")

// Entry describes one file or folder of a Store.
type Entry struct {
	Path    string    // slash-separated, relative to the store root, no leading/trailing slash
	Dir     bool      // true for a folder
	Size    int64     // byte size of a file, 0 for a folder
	ModTime time.Time // last modification; zero when the store does not know it (S3 folders)
	// Version changes when the content of the file changes ("" for folders).
	// It is cheap to get (no file is read for it): size and modification time
	// on disk, the ETag on S3. It may also change when the same bytes are
	// written again, and it is only comparable to versions of the same store.
	Version string
}

// Name returns the last element of the entry's path ("" for the root).
func (e Entry) Name() string {
	if e.Path == "" {
		return ""
	}
	return path.Base(e.Path)
}

// Store is a path-addressed folder. Every path argument goes through Clean,
// so callers may pass backslashes or surrounding slashes; "" is the root.
// Writes are atomic: a reader sees the old file or the new one, never a part.
type Store interface {
	// List returns the direct children of dir ("" = root), or every file and
	// dir below it when recursive; sorted by Path. A missing dir is
	// ErrNotFound (root never is).
	List(ctx context.Context, dir string, recursive bool) ([]Entry, error)
	// Stat describes the file or folder at p; the root is always a folder.
	Stat(ctx context.Context, p string) (Entry, error)
	// Read returns the bytes of the file at p (ErrNotFound for a missing
	// file or a folder).
	Read(ctx context.Context, p string) ([]byte, error)
	// Open streams the file at p, for files too big to hold in memory (the
	// multi-gigabyte token rows a cache syncs). Errors are those of Read; the
	// caller closes the reader.
	Open(ctx context.Context, p string) (io.ReadCloser, error)
	// Write creates or replaces the file, creating parent folders.
	Write(ctx context.Context, p string, data []byte) error
	// WriteFrom is Write with the bytes streamed from r, for files too big to
	// hold in memory. The file appears only once r is drained without error.
	WriteFrom(ctx context.Context, p string, r io.Reader) error
	// Create is Write that only succeeds when nothing exists at p yet
	// (ErrExists otherwise), decided atomically by the store itself: it is
	// the primitive of a lock that several processes, on several machines
	// for S3, take at once.
	Create(ctx context.Context, p string, data []byte) error
	// Delete removes a file, or a folder with everything below it. Missing is
	// not an error. The parent folder stays, even when it becomes empty.
	Delete(ctx context.Context, p string) error
	// Move renames a file or a folder (with its contents). The destination
	// must not exist (ErrExists otherwise); its parent folders are created.
	Move(ctx context.Context, from, to string) error
	// MkdirAll creates the folder p and any missing parents; an existing
	// folder is not an error.
	MkdirAll(ctx context.Context, p string) error
	// Close releases what the store holds (the open folder of store/local).
	// The one who opened the store closes it, after every user of it is done;
	// a user that was handed a store never closes it.
	Close() error
}

// Clean normalises p into a store path: backslashes become slashes,
// surrounding slashes are trimmed (a leading slash means "from the store
// root") and "." elements are dropped. A result of "" is the root. Paths with
// a ".." element, a drive letter, a UNC prefix or a NUL byte are ErrBadPath.
func Clean(p string) (string, error) {
	orig := p
	p = strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(p, "//") || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("%w: %q", ErrBadPath, orig)
	}
	for _, el := range strings.Split(p, "/") {
		if el == ".." {
			return "", fmt.Errorf("%w: %q", ErrBadPath, orig)
		}
	}
	p = strings.Trim(path.Clean("/"+p), "/")
	// The drive letter is checked on the result, so "/C:/x" and "./C:" are
	// caught too.
	if len(p) >= 2 && p[1] == ':' {
		return "", fmt.Errorf("%w: %q", ErrBadPath, orig)
	}
	return p, nil
}

// CleanFile is Clean for operations that need a non-root path.
func CleanFile(p string) (string, error) {
	c, err := Clean(p)
	if err != nil {
		return "", err
	}
	if c == "" {
		return "", fmt.Errorf("%w: the root is not allowed here", ErrBadPath)
	}
	return c, nil
}

// CleanMove cleans both ends of a Move and rejects moving a folder into
// itself.
func CleanMove(from, to string) (string, string, error) {
	f, err := CleanFile(from)
	if err != nil {
		return "", "", err
	}
	t, err := CleanFile(to)
	if err != nil {
		return "", "", err
	}
	if t == f || strings.HasPrefix(t, f+"/") {
		return "", "", fmt.Errorf("%w: cannot move %q into itself (%q)", ErrBadPath, f, t)
	}
	return f, t, nil
}
