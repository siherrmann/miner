package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/model"
)

// Seal seals the folder or file at p. The seal and its Merkle root live in
// the catalog, where Verify checks them; nothing is written into the project.
func (w *Workspace) Seal(ctx context.Context, p string) (seal.Sealed, error) {
	p, err := Clean(p)
	if err != nil {
		return seal.Sealed{}, err
	}
	var s seal.Sealed
	err = w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		var err error
		s, err = seal.Seal(tx, w.RootID, p, w.Actor)
		return err
	})
	return s, err
}

// Inherit is the value of an attribute of Attrs that drops the path's own
// value: it has the one of the folder above.
const Inherit = "inherit"

// Attrs are the own attributes UpdateAttrs sets on a path. "" leaves an
// attribute as it is, Inherit drops the path's own value.
//
// Parameters:
//   - Seal: open (lifts a seal; sealing goes through Seal) or Inherit, on a
//     folder or a file.
//   - Level: the density level of a folder (struct, ents, embed): which
//     knowledge layers index derives. It derives nothing itself: index applies
//     it (raising computes what is missing, lowering retracts what the higher
//     levels derived).
//   - Pipeline: the pipeline of a folder (knowledge, code, none).
//   - Head: the memory-head flag of a folder (on, off). The coder's head step
//     applies it (a path no longer under a folder with the flag on has its
//     atoms retracted from the head).
type Attrs struct {
	Seal     string
	Level    string
	Pipeline string
	Head     string
}

// own is the catalog value of the attribute value v ("" for Inherit).
func own(v string) string {
	if v == Inherit {
		return ""
	}
	return v
}

// UpdateAttrs sets the attributes a names on the path p in one transaction,
// each change journaled; a value the path already has changes nothing and
// journals nothing. A folder the catalog does not hold yet is created for the
// folder attributes (a folder can be configured before it has files); on a
// file they are refused.
func (w *Workspace) UpdateAttrs(ctx context.Context, p string, a Attrs) error {
	if l := own(a.Level); l != "" && catalog.LevelRank(l) < 0 {
		return fmt.Errorf("unknown level %q (struct, ents, embed, inherit): %w", a.Level, errInvalid)
	}
	if h := own(a.Head); h != "" && h != catalog.HeadOn && h != catalog.HeadOff {
		return fmt.Errorf("unknown head flag %q (on, off, inherit): %w", a.Head, errInvalid)
	}
	p, err := Clean(p)
	if err != nil {
		return err
	}
	return w.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if a.Seal != "" {
			if err := seal.SetSeal(tx, w.RootID, p, own(a.Seal), w.Actor); err != nil {
				return err
			}
		}
		if a.Level == "" && a.Pipeline == "" && a.Head == "" {
			return nil
		}
		if err := seal.EnsureFolders(tx, w.RootID, p); err != nil {
			return err
		}
		if a.Pipeline != "" {
			if err := seal.SetPipeline(tx, w.RootID, p, own(a.Pipeline), w.Actor); err != nil {
				return err
			}
		}
		if a.Level != "" {
			if err := w.setFolderAttr(tx, p, catalog.AttrLevel, own(a.Level), "level"); err != nil {
				return err
			}
		}
		if a.Head != "" {
			return w.setFolderAttr(tx, p, catalog.AttrHead, own(a.Head), "head")
		}
		return nil
	})
}

// setFolderAttr sets (val != "") or clears the own attribute attr of the
// folder p and journals it as an op event. A value the folder already has is
// no change and no event. A file is refused: these attributes belong to
// folders.
func (w *Workspace) setFolderAttr(tx *catalog.Tx, p, attr, val, op string) error {
	e, err := tx.GetEntry(w.RootID, p)
	if err != nil {
		return err
	}
	if e.Kind != catalog.KindFolder {
		return fmt.Errorf("%q is a file; the %s attribute belongs to folders: %w", p, op, errInvalid)
	}
	if e.Attrs[attr] == val {
		return nil
	}
	if val == "" {
		delete(e.Attrs, attr)
	} else {
		if e.Attrs == nil {
			e.Attrs = map[string]string{}
		}
		e.Attrs[attr] = val
	}
	if err := tx.UpdateEntry(e); err != nil {
		return err
	}
	_, err = tx.AppendEvent(catalog.Event{Root: w.RootID, Actor: w.Actor, Op: op, Path: p, Payload: val})
	return err
}

// GetFolder reads the attributes of the folder p: its own seal, level,
// pipeline and head flag ("" = none of its own) and the effective level and
// pipeline. PipelineEffective is "" when no folder above sets one: index then
// uses its default pipeline. A folder the catalog does not hold yet has no own
// values and the effective ones of its nearest ancestor that it holds.
func (w *Workspace) GetFolder(ctx context.Context, p string) (model.Folder, error) {
	p, err := Clean(p)
	if err != nil {
		return model.Folder{}, err
	}
	a := model.Folder{Path: p}
	err = w.Cat.View(ctx, func(tx *catalog.Tx) error {
		pipelineFound := false
		for q := p; ; q = catalog.Parent(q) {
			e, err := tx.GetEntry(w.RootID, q)
			if err != nil && !errors.Is(err, catalog.ErrNotFound) {
				return err
			}
			if err == nil {
				if q == p {
					a.Seal, a.Level, a.Pipeline, a.Head = e.Seal, e.Attrs[catalog.AttrLevel], e.Pipeline, e.Attrs[catalog.AttrHead]
				}
				if a.LevelEffective == "" {
					a.LevelEffective = e.Attrs[catalog.AttrLevel]
				}
				if !pipelineFound {
					a.PipelineEffective, pipelineFound = e.PipelineEff, true
				}
			}
			if q == "" {
				break
			}
		}
		if a.LevelEffective == "" {
			a.LevelEffective = catalog.LevelStruct
		}
		return nil
	})
	return a, err
}

// ListFolder lists the folders the catalog holds at or below root ("" = all),
// in path order, with their attributes as GetFolder reads them.
func (w *Workspace) ListFolder(ctx context.Context, root string) ([]model.Folder, error) {
	root, err := Clean(root)
	if err != nil {
		return nil, err
	}
	levels, err := w.Levels(ctx)
	if err != nil {
		return nil, err
	}
	var out []model.Folder
	err = w.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(w.RootID, "", catalog.EntryFilter{Kind: catalog.KindFolder})
		for _, e := range es {
			if root != "" && e.Path != root && !strings.HasPrefix(e.Path, root+"/") {
				continue
			}
			out = append(out, model.Folder{
				Path: e.Path, Seal: e.Seal, Level: e.Attrs[catalog.AttrLevel], Pipeline: e.Pipeline, Head: e.Attrs[catalog.AttrHead],
				LevelEffective: levels.Of(e.Path), PipelineEffective: e.PipelineEff,
			})
		}
		return err
	})
	return out, err
}

// Heads is the memory-head flag of every folder, read once.
type Heads struct{ own map[string]string }

// Heads reads the own head flags of all folders.
func (w *Workspace) Heads(ctx context.Context) (*Heads, error) {
	h := &Heads{own: map[string]string{}}
	err := w.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(w.RootID, "", catalog.EntryFilter{Kind: catalog.KindFolder})
		for _, e := range es {
			if v := e.Attrs[catalog.AttrHead]; v != "" {
				h.own[e.Path] = v
			}
		}
		return err
	})
	return h, err
}

// Own returns the folders that set a flag of their own (path -> on|off).
func (h *Heads) Own() map[string]string { return h.own }

// Any reports whether some folder has the flag on.
func (h *Heads) Any() bool {
	for _, v := range h.own {
		if v == catalog.HeadOn {
			return true
		}
	}
	return false
}

// On reports the effective flag of a file or folder path.
func (h *Heads) On(p string) bool {
	for q := p; ; q = catalog.Parent(q) {
		if v := h.own[q]; v != "" {
			return v == catalog.HeadOn
		}
		if q == "" {
			return false
		}
	}
}

// Levels is the density level of every folder, read once.
type Levels struct{ own map[string]string }

// Levels reads the own levels of all folders.
func (w *Workspace) Levels(ctx context.Context) (*Levels, error) {
	l := &Levels{own: map[string]string{}}
	err := w.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(w.RootID, "", catalog.EntryFilter{Kind: catalog.KindFolder})
		for _, e := range es {
			if v := e.Attrs[catalog.AttrLevel]; v != "" {
				l.own[e.Path] = v
			}
		}
		return err
	})
	return l, err
}

// Own returns the folders that set a level of their own (path -> level).
func (l *Levels) Own() map[string]string { return l.own }

// Of returns the effective level of a file or folder path.
func (l *Levels) Of(p string) string {
	for q := p; ; q = catalog.Parent(q) { // a file never sets a level, so this also resolves a folder's own
		if v := l.own[q]; v != "" {
			return v
		}
		if q == "" {
			return catalog.LevelStruct
		}
	}
}
