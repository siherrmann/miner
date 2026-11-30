package db

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// maxListedConflicts is how many of the files a copy would overwrite an ExistsError names.
const maxListedConflicts = 5

// ExistsError is what a command answers when it would write over something that is already
// there and was not told to (--force). It says what would be replaced and how to confirm, so the
// one who reads it -- an agent, usually -- can decide instead of finding out afterwards.
type ExistsError struct {
	// Path is the destination that exists.
	Path string
	// IsDir: the destination is a folder (a move of a folder, a copy of a folder).
	IsDir bool
	// Files are some of the files a copy of a folder would overwrite (Path is the folder), More
	// the number of further ones.
	Files []string
	More  int
}

// Error says what would be replaced and how to confirm it with --force.
func (e *ExistsError) Error() string {
	switch {
	case len(e.Files) > 0:
		list := strings.Join(e.Files, ", ")
		if e.More > 0 {
			list += fmt.Sprintf(" and %d more", e.More)
		}
		return fmt.Sprintf("%d file(s) in destination %s already exist (%s), if you really want to overwrite them use --force (the replaced content is kept in the history)", len(e.Files)+e.More, e.Path, list)
	case e.IsDir:
		return fmt.Sprintf("destination folder %s already exists, if you really want to replace it with everything in it use --force (the replaced files are kept in the history)", e.Path)
	}
	return fmt.Sprintf("destination file %s already exists, if you really want to overwrite it use --force (the replaced content is kept in the history)", e.Path)
}

// Unwrap is model.ErrExists, so errors.Is tells an existing destination apart.
func (e *ExistsError) Unwrap() error { return model.ErrExists }

// pathInside reports whether the store path p is the folder dir or lies
// below it.
func pathInside(dir, p string) bool {
	return p == dir || dir == "" || strings.HasPrefix(p, dir+"/")
}

// sameEntry reports whether src and dst name one file: equal paths, or, on a
// file system that ignores case, two spellings of one name whose entry is the
// same (a rename that only changes the case).
func sameEntry(src, dst string, srcInfo, dstInfo store.Entry) bool {
	return src == dst || (strings.EqualFold(src, dst) && srcInfo.Dir == dstInfo.Dir && srcInfo.Size == dstInfo.Size && srcInfo.Version == dstInfo.Version)
}

// clearDestination makes room for src at dst: nothing to do when dst is free, or when it is src
// itself (a rename that only changes the spelling of the name). An existing destination is an
// ExistsError unless force says it may be replaced; then it is deleted the way `delete file` /
// `delete folder` would, so what was there is recorded in the history and can be reverted. A file
// never replaces a folder and a folder never replaces a file, force or not.
func (db *DB) clearDestination(ctx context.Context, src, dst string, srcInfo store.Entry, force bool) error {
	dstInfo, err := db.Layout.Store.Stat(ctx, dst)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if sameEntry(src, dst, srcInfo, dstInfo) {
		return nil
	}
	if dstInfo.Dir != srcInfo.Dir {
		return fmt.Errorf("destination %s is a %s and %s is a %s: a %s cannot replace a %s, move it to a path of its own",
			dst, kindName(dstInfo.Dir), src, kindName(srcInfo.Dir), kindName(srcInfo.Dir), kindName(dstInfo.Dir))
	}
	if !force {
		return &ExistsError{Path: dst, IsDir: dstInfo.Dir}
	}
	if pathInside(src, dst) || pathInside(dst, src) {
		return fmt.Errorf("cannot replace %s with %s: one lies inside the other", dst, src)
	}
	if dstInfo.Dir {
		return db.DeleteFolder(ctx, dst)
	}
	return db.DeleteFile(ctx, dst)
}

// requireKind checks that src exists and is of the kind want ("file" or
// "folder", see kindName), for the verbs that have one command per kind
// (move, copy). Refusing the other kind, rather than quietly doing the right
// thing for whatever was handed in, is the point of having two commands: the
// error names the command that would have worked.
func (db *DB) requireKind(ctx context.Context, verb, src, dst, want string) (store.Entry, error) {
	info, err := db.Layout.Store.Stat(ctx, src)
	if err != nil {
		return store.Entry{}, fmt.Errorf("failed to stat source %s: %w", src, err)
	}
	if have := kindName(info.Dir); have != want {
		return store.Entry{}, fmt.Errorf("%s is a %s -- use: %s %s %s --to %s", src, have, verb, have, src, dst)
	}
	return info, nil
}

// kindName is "folder" or "file".
func kindName(isDir bool) string {
	if isDir {
		return "folder"
	}
	return "file"
}

// conflicts lists the files below src whose counterpart below dst exists, for a copy of a folder
// that must not overwrite anything.
func (db *DB) conflicts(ctx context.Context, src, dst string) ([]string, error) {
	entries, err := db.Layout.Store.List(ctx, src, true)
	if err != nil {
		return nil, fmt.Errorf("failed to list %s: %w", src, err)
	}
	var found []string
	for _, e := range entries {
		if e.Dir {
			continue
		}
		target := path.Join(dst, strings.TrimPrefix(e.Path, src+"/"))
		if _, err := db.Layout.Store.Stat(ctx, target); err == nil {
			found = append(found, target)
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	return found, nil
}
