package miner

import (
	"context"
	"errors"
	"fmt"
	pathpkg "path"
	"sort"

	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// CreateFolder creates the folder f.Path with any missing parents.
func (m *Miner) CreateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error) {
	if err := model.Validate(f, model.TagCreate); err != nil {
		return nil, err
	}
	if err := m.mutate(ctx, func(d *db.DB) error { return d.CreateFolder(ctx, f.Path) }); err != nil {
		return nil, err
	}
	return m.GetFolder(ctx, f.Path, model.FolderOptions{})
}

// UpdateFolder changes the attributes of the folder f.Path that f sets: its
// seal, density level, pipeline and memory-head flag ("" leaves one as it is,
// inherit drops the folder's own value). Every change is journaled; a level
// or a pipeline takes effect with the next Index.
func (m *Miner) UpdateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error) {
	if err := model.Validate(f, model.TagUpdate); err != nil {
		return nil, err
	}
	if err := m.journal(ctx, func(d *db.DB) error { return d.UpdateFolder(ctx, f) }); err != nil {
		return nil, err
	}
	return m.GetFolder(ctx, f.Path, model.FolderOptions{})
}

// DeleteFolder deletes the folder path with everything below it, every file
// recorded in the history.
func (m *Miner) DeleteFolder(ctx context.Context, path string) error {
	return m.mutate(ctx, func(d *db.DB) error { return d.DeleteFolder(ctx, path) })
}

// GetFolder reads the folder path ("" = the project root): its direct entries
// (folders first, each with the number of entries it holds; files with their
// size), with opts.Recursive the tree below them, and, once the project has a
// knowledge workspace, its attributes.
func (m *Miner) GetFolder(ctx context.Context, path string, opts model.FolderOptions) (*model.Folder, error) {
	dir, err := store.Clean(path)
	if err != nil {
		return nil, err
	}
	out := &model.Folder{Path: dir}
	exists, err := m.layout.HistoryExists(ctx)
	if err != nil {
		return nil, err
	}
	if exists {
		if err := m.workspace(ctx, func(ws *knowledge.Workspace) error {
			a, err := ws.GetFolder(ctx, dir)
			*out = a
			return err
		}); err != nil {
			return nil, err
		}
	}
	noise := db.NewIgnoreSet(!opts.All)
	out.Entries, err = m.entries(ctx, dir, opts.Recursive, noise)
	// The scope of documents handed in (CreateDoc) is a folder of the
	// workspace only: it has attributes and no entries in the store.
	if errors.Is(err, store.ErrNotFound) && exists {
		var known bool
		if kerr := m.workspace(ctx, func(ws *knowledge.Workspace) error {
			folders, err := ws.ListFolder(ctx, dir)
			known = len(folders) > 0 && folders[0].Path == dir
			return err
		}); kerr != nil {
			return nil, kerr
		}
		if known {
			return out, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// entries are the entries of the folder dir, folders first; with recursive
// every folder's own as its Children, except below a folder of noise.
func (m *Miner) entries(ctx context.Context, dir string, recursive bool, noise db.IgnoreSet) ([]model.Entry, error) {
	items, err := m.layout.Store.List(ctx, dir, false)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Dir && !items[j].Dir })
	var out []model.Entry
	for _, it := range items {
		e := model.Entry{Path: it.Path, Dir: it.Dir, Size: it.Size}
		if it.Dir {
			sub, err := m.layout.Store.List(ctx, it.Path, false)
			if err != nil {
				return nil, fmt.Errorf("list %s: %w", it.Path, err)
			}
			e.Items = len(sub)
			switch {
			case recursive && noise[pathpkg.Base(it.Path)]:
				e.Skipped = true
			case recursive:
				if e.Children, err = m.entries(ctx, it.Path, true, noise); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// ListFolder lists the folders the knowledge workspace knows at or below
// filter.Root with their attributes, in path order; with filter.Own only the
// folders that set an attribute of their own. A project without a workspace
// has none.
func (m *Miner) ListFolder(ctx context.Context, filter model.FolderFilter) ([]model.Folder, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	exists, err := m.layout.HistoryExists(ctx)
	if err != nil || !exists {
		return nil, err
	}
	var all []model.Folder
	if err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		all, err = ws.ListFolder(ctx, filter.Root)
		return err
	}); err != nil {
		return nil, err
	}
	if !filter.Own {
		return all, nil
	}
	var own []model.Folder
	for _, f := range all {
		if f.Seal != "" || f.Level != "" || f.Pipeline != "" || f.Head != "" {
			own = append(own, f)
		}
	}
	return own, nil
}

// MoveFolder renames the folder src with everything below it to dst and
// returns the files whose references opts.UpdateRefs rewrote.
func (m *Miner) MoveFolder(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error) {
	var rewritten []string
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		rewritten, err = d.MoveFolder(ctx, src, dst, opts)
		return err
	})
	return rewritten, err
}

// CopyFolder copies the folder src with everything below it to dst
// (opts.Force: replacing what is there).
func (m *Miner) CopyFolder(ctx context.Context, src, dst string, opts model.CopyOptions) error {
	return m.mutate(ctx, func(d *db.DB) error { return d.CopyFolder(ctx, src, dst, opts) })
}
