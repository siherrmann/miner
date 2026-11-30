// Package seal implements the two independent folder attributes of the
// knowledge workspace (plan 10.3):
//
//   - seal: "" (inherit) / open / sealed. Whether contents may be changed.
//   - pipeline: "" (inherit) / knowledge / code / none. Which derivations run.
//
// The effective value of both is denormalized into every entry (SealEff,
// PipelineEff) and re-computed for the subtree when an own value is set
// (rare), so the write check is one catalog lookup.
package seal

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
)

// ErrSealed is wrapped by every refusal caused by a seal.
var ErrSealed = errors.New("sealed")

// SealedError says which path was refused and which folder holds the seal.
type SealedError struct {
	Path string // what was about to be changed
	By   string // folder carrying the own "sealed" value ("" = the root)
	Seq  int64  // event number of the seal, 0 if unknown
	Op   string // what was attempted
}

// Error names the refused path and the folder holding the seal.
func (e *SealedError) Error() string {
	by := e.By
	if by == "" {
		by = "(root)"
	}
	return fmt.Sprintf("refusing to %s %q: it is sealed (folder %q, seal event #%d); a sealed tree is read-only",
		e.Op, e.Path, by, e.Seq)
}

// Unwrap makes every SealedError match ErrSealed with errors.Is.
func (e *SealedError) Unwrap() error { return ErrSealed }

// EnsureRoot creates the root folder entry of root if it does not exist, with
// the given defaults (empty = open / none).
func EnsureRoot(tx *catalog.Tx, root, sealDefault, pipelineDefault string) (catalog.Entry, error) {
	e, err := tx.GetEntry(root, "")
	if err == nil {
		return e, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return e, err
	}
	e = catalog.Entry{Root: root, Path: "", Kind: catalog.KindFolder, Seal: sealDefault, Pipeline: pipelineDefault}
	e.SealEff = orDefault(sealDefault, catalog.SealOpen)
	e.PipelineEff = pipelineDefault
	return e, tx.InsertEntry(e)
}

// orDefault is v, or d when v is empty (inherit).
func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// effective returns the effective seal and pipeline at path. If path does not
// exist (a file about to be created) the nearest existing ancestor decides.
func effective(tx *catalog.Tx, root, path string) (sealEff, pipelineEff string, err error) {
	for p := path; ; p = catalog.Parent(p) {
		e, gerr := tx.GetEntry(root, p)
		if gerr == nil {
			return orDefault(e.SealEff, catalog.SealOpen), e.PipelineEff, nil
		}
		if !errors.Is(gerr, catalog.ErrNotFound) {
			return "", "", gerr
		}
		if p == "" {
			return catalog.SealOpen, "", nil // no root row yet: nothing is sealed
		}
	}
}

// Inherit fills the effective fields of a new entry from its parent (own
// values win). The parent must exist or the nearest ancestor is used.
func Inherit(tx *catalog.Tx, e *catalog.Entry) error {
	ps, pp, err := effective(tx, e.Root, catalog.Parent(e.Path))
	if err != nil {
		return err
	}
	e.SealEff = orDefault(e.Seal, ps)
	e.PipelineEff = orDefault(e.Pipeline, pp)
	return nil
}

// origin finds the folder whose own value makes path sealed, and the seal event
// number recorded there. Only used to build error messages.
func origin(tx *catalog.Tx, root, path string) (by string, seq int64) {
	for p := path; ; p = catalog.Parent(p) {
		if e, err := tx.GetEntry(root, p); err == nil && e.Seal == catalog.SealSealed {
			// A missing or unreadable number only weakens the message, so it reads as 0.
			n, _ := strconv.ParseInt(e.Attrs["seal_seq"], 10, 64)
			return p, n
		}
		if p == "" {
			return "", 0
		}
	}
}

// CheckWrite refuses a change to path (create, update, delete, rename source
// or destination) when path or its nearest existing ancestor is sealed.
func CheckWrite(tx *catalog.Tx, root, path, op string) error {
	eff, _, err := effective(tx, root, path)
	if err != nil {
		return err
	}
	if eff == catalog.SealSealed {
		by, seq := origin(tx, root, path)
		return &SealedError{Path: path, By: by, Seq: seq, Op: op}
	}
	return nil
}

// CheckSubtree refuses an operation on the folder path as a whole (delete,
// move, rename) when path itself or anything below it is sealed: an open
// parent may not remove or move a sealed child.
func CheckSubtree(tx *catalog.Tx, root, path, op string) error {
	if err := CheckWrite(tx, root, path, op); err != nil {
		return err
	}
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	hit, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{SealEff: catalog.SealSealed, Limit: 1})
	if err != nil {
		return err
	}
	if len(hit) > 0 {
		by, seq := origin(tx, root, hit[0].Path)
		return &SealedError{Path: hit[0].Path, By: by, Seq: seq, Op: op + " (it contains sealed content)"}
	}
	return nil
}

// recompute re-derives SealEff/PipelineEff for the subtree of path (including
// path) from the own values, top-down. Entries are visited parent-first because
// a parent path is a strict prefix of its children.
func recompute(tx *catalog.Tx, root, path string) error {
	top, err := tx.GetEntry(root, path)
	if err != nil {
		return err
	}
	ps, pp := catalog.SealOpen, ""
	if path != "" {
		ps, pp, err = effective(tx, root, catalog.Parent(path))
		if err != nil {
			return err
		}
	}
	type eff struct{ s, p string }
	effs := map[string]eff{}
	top.SealEff = orDefault(top.Seal, ps)
	top.PipelineEff = orDefault(top.Pipeline, pp)
	if err := tx.UpdateEntry(top); err != nil {
		return err
	}
	effs[path] = eff{top.SealEff, top.PipelineEff}
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	subs, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{})
	if err != nil {
		return err
	}
	for _, e := range subs {
		if e.Path == path {
			continue
		}
		par := effs[catalog.Parent(e.Path)]
		n := eff{orDefault(e.Seal, par.s), orDefault(e.Pipeline, par.p)}
		effs[e.Path] = n
		if e.SealEff != n.s || e.PipelineEff != n.p {
			e.SealEff, e.PipelineEff = n.s, n.p
			if err := tx.UpdateEntry(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// leaves lists the files of the subtree at path with names relative to it. The
// ManifestName file is not part of the manifest.
func leaves(tx *catalog.Tx, root, path string) ([]Leaf, error) {
	e, err := tx.GetEntry(root, path)
	if err != nil {
		return nil, err
	}
	if e.Kind == catalog.KindFile {
		return []Leaf{{Name: catalog.Base(path), Blob: e.Blob}}, nil
	}
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	files, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{Kind: catalog.KindFile})
	if err != nil {
		return nil, err
	}
	out := make([]Leaf, 0, len(files))
	for _, f := range files {
		name := strings.TrimPrefix(f.Path, prefix)
		if catalog.Base(f.Path) == ManifestName {
			continue
		}
		if f.Blob == "" {
			return nil, fmt.Errorf("cannot seal: %s has no content hash yet (scan first)", f.Path)
		}
		out = append(out, Leaf{Name: name, Blob: f.Blob})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Sealed is the result of Seal.
type Sealed struct {
	Root   string // merkle root
	Seq    int64  // event number
	Leaves []Leaf
}

// Seal makes the folder or file at path sealed: it computes the Merkle
// manifest over all files below, stores root and event number in the entry,
// propagates the effective value, and appends a "seal" event. A descendant with
// an explicit "open" blocks it (a sealed tree may not contain an open island).
func Seal(tx *catalog.Tx, root, path, actor string) (Sealed, error) {
	e, err := tx.GetEntry(root, path)
	if err != nil {
		return Sealed{}, fmt.Errorf("seal %q: %w", path, err)
	}
	if e.Seal == catalog.SealSealed {
		return Sealed{}, fmt.Errorf("%q is already sealed", path)
	}
	if path != "" {
		eff, _, err := effective(tx, root, catalog.Parent(path))
		if err != nil {
			return Sealed{}, fmt.Errorf("seal %q: %w", path, err)
		}
		if eff == catalog.SealSealed {
			return Sealed{}, fmt.Errorf("%q is already inside a sealed folder", path)
		}
	}
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	subs, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{})
	if err != nil {
		return Sealed{}, err
	}
	for _, s := range subs {
		if s.Path != path && s.Seal == catalog.SealOpen {
			return Sealed{}, fmt.Errorf("cannot seal %q: %q is explicitly open inside it (a sealed tree has no open islands)", path, s.Path)
		}
	}
	leaves, err := leaves(tx, root, path)
	if err != nil {
		return Sealed{}, err
	}
	mroot := merkleRoot(leaves)
	payload, _ := json.Marshal(map[string]any{"merkle": mroot, "files": len(leaves)})
	ev, err := tx.AppendEvent(catalog.Event{Root: root, Actor: actor, Op: "seal", Path: path, Payload: string(payload)})
	if err != nil {
		return Sealed{}, err
	}
	e.Seal = catalog.SealSealed
	if e.Attrs == nil {
		e.Attrs = map[string]string{}
	}
	e.Attrs["seal_root"] = mroot
	e.Attrs["seal_seq"] = fmt.Sprint(ev.Seq)
	e.Attrs["seal_files"] = fmt.Sprint(len(leaves))
	if err := tx.UpdateEntry(e); err != nil {
		return Sealed{}, err
	}
	if err := recompute(tx, root, path); err != nil {
		return Sealed{}, err
	}
	return Sealed{Root: mroot, Seq: ev.Seq, Leaves: leaves}, nil
}

// SetSeal sets the own seal of the folder or file at path to open or to ""
// (inherit) and re-derives the subtree. The change is journaled. Sealing goes
// through Seal, which records the manifest. Only an explicit open lifts a
// seal, so inheriting on a sealed path is refused; an open path inside a
// sealed tree is refused too (a sealed tree has no open islands).
func SetSeal(tx *catalog.Tx, root, path, own, actor string) error {
	switch own {
	case "", catalog.SealOpen:
	default:
		return fmt.Errorf("unknown own seal %q (open, or empty to inherit; sealing goes through Seal)", own)
	}
	e, err := tx.GetEntry(root, path)
	if err != nil {
		return fmt.Errorf("seal of %q: %w", path, err)
	}
	if own == "" && e.Seal == catalog.SealSealed {
		return fmt.Errorf("%q is sealed: only an explicit open lifts a seal", path)
	}
	if own == catalog.SealOpen && path != "" {
		eff, _, err := effective(tx, root, catalog.Parent(path))
		if err != nil {
			return fmt.Errorf("seal of %q: %w", path, err)
		}
		if eff == catalog.SealSealed {
			by, _ := origin(tx, root, catalog.Parent(path))
			return fmt.Errorf("cannot open %q: it is inside the sealed folder %q (a sealed tree has no open islands)", path, by)
		}
	}
	e.Seal = own
	for _, k := range []string{"seal_root", "seal_seq", "seal_files"} {
		delete(e.Attrs, k)
	}
	if err := tx.UpdateEntry(e); err != nil {
		return err
	}
	op := "open"
	if own == "" {
		op = "inherit-seal"
	}
	if _, err := tx.AppendEvent(catalog.Event{Root: root, Actor: actor, Op: op, Path: path}); err != nil {
		return err
	}
	return recompute(tx, root, path)
}

// SetPipeline sets the own pipeline of path ("" = inherit) and re-derives the
// subtree. The change is journaled; the value path already has is no change.
func SetPipeline(tx *catalog.Tx, root, path, pipeline, actor string) error {
	switch pipeline {
	case "", catalog.PipelineKnowledge, catalog.PipelineCode, catalog.PipelineNone:
	default:
		return fmt.Errorf("unknown pipeline %q (knowledge, code, none)", pipeline)
	}
	e, err := tx.GetEntry(root, path)
	if err != nil {
		return err
	}
	if e.Pipeline == pipeline {
		return nil
	}
	e.Pipeline = pipeline
	if err := tx.UpdateEntry(e); err != nil {
		return err
	}
	if _, err := tx.AppendEvent(catalog.Event{Root: root, Actor: actor, Op: "pipeline", Path: path, Payload: pipeline}); err != nil {
		return err
	}
	return recompute(tx, root, path)
}

// Problem is one thing Verify found wrong.
type Problem struct {
	Path   string
	Detail string
}

// Verify re-computes the Merkle root of every folder at or below path whose
// own value is "sealed" and compares it with the stored one. Anything added,
// removed or re-hashed below a sealed folder since the seal shows up here.
func Verify(tx *catalog.Tx, root, path string) (checked int, problems []Problem, err error) {
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	cands, err := tx.ScanEntries(root, prefix, catalog.EntryFilter{SealEff: catalog.SealSealed})
	if err != nil {
		return 0, nil, err
	}
	if self, gerr := tx.GetEntry(root, path); gerr == nil && self.Seal == catalog.SealSealed && path != "" {
		cands = append([]catalog.Entry{self}, cands...)
	}
	for _, c := range cands {
		if c.Seal != catalog.SealSealed {
			continue
		}
		checked++
		leaves, lerr := leaves(tx, root, c.Path)
		if lerr != nil {
			problems = append(problems, Problem{c.Path, lerr.Error()})
			continue
		}
		if got := merkleRoot(leaves); got != c.Attrs["seal_root"] {
			problems = append(problems, Problem{c.Path, fmt.Sprintf("merkle root changed since seal event #%s: stored %.12s, now %.12s (%d files)",
				c.Attrs["seal_seq"], c.Attrs["seal_root"], got, len(leaves))})
		}
	}
	return checked, problems, nil
}

// EnsureFolders creates the missing folder entries from the top down to dir,
// each inheriting the effective seal and pipeline of its parent.
func EnsureFolders(tx *catalog.Tx, root, dir string) error {
	if dir == "" {
		return nil
	}
	for _, a := range append(catalog.Ancestors(dir)[1:], dir) {
		if _, err := tx.GetEntry(root, a); err == nil {
			continue
		} else if !errors.Is(err, catalog.ErrNotFound) {
			return err
		}
		e := catalog.Entry{Root: root, Path: a, Kind: catalog.KindFolder}
		if err := Inherit(tx, &e); err != nil {
			return err
		}
		if err := tx.InsertEntry(e); err != nil {
			return err
		}
	}
	return nil
}
