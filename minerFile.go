package miner

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// CreateFile creates the file f.Path with f.Content (f.Force: replacing one
// that is there), records it in the history and parses it into the index.
func (m *Miner) CreateFile(ctx context.Context, f *model.File) (*model.File, error) {
	if err := model.Validate(f, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) error { return d.CreateFile(ctx, f) }); err != nil {
		return nil, err
	}
	return m.GetFile(ctx, f.Path)
}

// UpdateFile replaces the content of the file f.Path with f.Content exactly as
// given, or with f.Seal set changes its seal instead.
func (m *Miner) UpdateFile(ctx context.Context, f *model.File) (*model.File, error) {
	if err := model.Validate(f, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) error { return d.UpdateFile(ctx, f) }); err != nil {
		return nil, err
	}
	out, err := m.GetFile(ctx, f.Path)
	if err != nil {
		return nil, err
	}
	out.Seal = f.Seal
	return out, nil
}

// DeleteFile deletes the file path, recorded in the history.
func (m *Miner) DeleteFile(ctx context.Context, path string) error {
	return m.mutate(ctx, func(d *db.DB) error { return d.DeleteFile(ctx, path) })
}

// GetFile reads the file path: its content and size, and whether it can
// carry a descriptor.
func (m *Miner) GetFile(ctx context.Context, path string) (*model.File, error) {
	p, err := store.CleanFile(path)
	if err != nil {
		return nil, err
	}
	e, err := m.layout.Store.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if e.Dir {
		return nil, fmt.Errorf("%s is a folder: %w", p, model.ErrInvalid)
	}
	content, err := m.layout.Store.Read(ctx, p)
	if err != nil {
		return nil, err
	}
	return &model.File{Path: p, Content: string(content), Size: e.Size, Describable: m.db.Describable(ctx, p)}, nil
}

// ListFile lists the files of filter.Folder (with Recursive the files below
// it too), in path order. Without All the files the index leaves out (the
// default skipped folders, .gitignore, .minerignore) are left out here too;
// test files and files no grammar reads are listed.
func (m *Miner) ListFile(ctx context.Context, filter model.FileFilter) ([]model.File, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	root, err := store.Clean(filter.Folder)
	if err != nil {
		return nil, err
	}
	direct := func(p string) bool {
		rel := strings.TrimPrefix(p, root+"/")
		if root == "" {
			rel = p
		}
		return filter.Recursive || !strings.Contains(rel, "/")
	}
	var out []model.File
	add := func(e store.Entry) {
		if !e.Dir && direct(e.Path) {
			out = append(out, model.File{Path: e.Path, Size: e.Size, Describable: m.db.Describable(ctx, e.Path)})
		}
	}
	if filter.All {
		entries, err := m.layout.Store.List(ctx, root, filter.Recursive)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			add(e)
		}
		return out, nil
	}
	walker, err := m.walker(ctx)
	if err != nil {
		return nil, err
	}
	err = walker.WalkFiles(ctx, root, func(e store.Entry) error {
		add(e)
		return nil
	})
	return out, err
}

// walker is a database that walks the project the way a file search does:
// the default skipped folders, .gitignore and .minerignore, and only junk
// like AppleDouble files as file patterns, so test files are found too.
func (m *Miner) walker(ctx context.Context) (*db.DB, error) {
	walker, err := db.New(nil)
	if err != nil {
		return nil, err
	}
	walker.Exclude = db.NewExcludeSet(false, db.DefaultJunkFilePatterns...)
	// After Ignore is set: UseLayout leaves the data folder out of the walk.
	if err := walker.UseLayout(ctx, m.layout); err != nil {
		return nil, err
	}
	return walker, nil
}

// MoveFile renames the file src to dst and returns the files whose references
// opts.UpdateRefs rewrote.
func (m *Miner) MoveFile(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error) {
	var rewritten []string
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		rewritten, err = d.MoveFile(ctx, src, dst, opts)
		return err
	})
	return rewritten, err
}

// CopyFile copies the file src to dst (opts.Force: replacing one that is
// there).
func (m *Miner) CopyFile(ctx context.Context, src, dst string, opts model.CopyOptions) error {
	return m.mutate(ctx, func(d *db.DB) error { return d.CopyFile(ctx, src, dst, opts) })
}
