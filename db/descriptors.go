package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// Descriptor is what the project says one path is for.
//
// A folder or a file is described here and nowhere else: there is no comment
// to put it in, and a README is the wrong shape for "what does this one file
// own". A function or type is described by its doc comment when it exists in
// the code (see DocComment) -- the comment IS the descriptor, so it cannot
// drift from the code beside it -- and only lives here while it is planned,
// meaning a design has named it before anyone has written it.
//
// Path is the key: "core/agent" (a folder), "core/agent/run.go" (a file), or
// "core/agent/run.go:Run" (a symbol -- the same ref resolveNode takes).
type Descriptor struct {
	Path string
	Kind string
	Text string // may span several lines

	// Planned marks a descriptor for something that is not on disk yet. It
	// is what a design writes before the code exists, and it stops being
	// planned the moment the thing appears.
	Planned bool

	// Hash fingerprints what Text was written against -- a file's content, a
	// folder's list of entries -- so a later change to it can be noticed
	// (model.StatusStale). "" for a planned entry.
	Hash string

	Updated time.Time
}

// descriptorStore is the descriptor store: small enough to live entirely in
// memory and be saved whole. It is deliberately not part of thinIndex: the
// index is rebuilt from source and rewritten by every mutation, and what a
// person or a model wrote about a folder is not something source can rebuild.
type descriptorStore struct {
	byPath map[string]*Descriptor
	dirty  bool
}

// newDescriptors is an empty, clean descriptor set.
func newDescriptors() *descriptorStore {
	return &descriptorStore{byPath: make(map[string]*Descriptor)}
}

// Get returns the stored descriptor for path, or nil.
func (d *descriptorStore) Get(path string) *Descriptor { return d.byPath[path] }

// All returns every stored descriptor, ordered by path.
func (d *descriptorStore) All() []*Descriptor {
	out := make([]*Descriptor, 0, len(d.byPath))
	for _, v := range d.byPath {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// put stores desc under its path and marks the set dirty.
func (d *descriptorStore) put(desc *Descriptor) {
	d.byPath[desc.Path] = desc
	d.dirty = true
}

// remove drops the descriptor of path and marks the set dirty.
func (d *descriptorStore) remove(path string) {
	if _, ok := d.byPath[path]; ok {
		delete(d.byPath, path)
		d.dirty = true
	}
}

// underPath reports whether key is path itself, something inside it (a file
// or folder below a folder, a symbol inside a file), or a symbol of one of
// those.
func underPath(key, path string) bool {
	if key == path || strings.HasPrefix(key, path+"/") || strings.HasPrefix(key, path+":") {
		return true
	}
	return false
}

// rekey moves every descriptor at or under src to the same place under dst.
func (d *descriptorStore) rekey(src, dst string) {
	var moved []*Descriptor
	for key, desc := range d.byPath {
		if underPath(key, src) {
			moved = append(moved, desc)
			delete(d.byPath, key)
		}
	}
	for _, desc := range moved {
		desc.Path = dst + strings.TrimPrefix(desc.Path, src)
		d.byPath[desc.Path] = desc
	}
	if len(moved) > 0 {
		d.dirty = true
	}
}

// drop removes every descriptor at or under path.
func (d *descriptorStore) drop(path string) {
	for key := range d.byPath {
		if underPath(key, path) {
			delete(d.byPath, key)
			d.dirty = true
		}
	}
}

// normalizePath turns a caller's spelling of a path into the store's key:
// slash-separated, cleaned, no leading "./" and no trailing slash. A
// symbol ref keeps its ":Name" suffix.
func normalizePath(path string) string {
	name := ""
	if i := strings.LastIndex(path, ":"); i != -1 {
		path, name = path[:i], path[i:]
	}
	path = filepath.ToSlash(filepath.Clean(path))
	if path == "." && name == "" {
		return "."
	}
	return strings.TrimPrefix(path, "./") + name
}

// storePath is the store path of a descriptor's path ("." is the root). A
// path that leaves the store is returned as it is, so the lookup of it finds
// nothing.
func storePath(p string) string {
	c, err := store.Clean(p)
	if err != nil {
		return p
	}
	return c
}

// loadDescriptors reads the store from layout, or an empty one if nothing has
// been saved yet.
func loadDescriptors(ctx context.Context, layout Layout) (*descriptorStore, error) {
	d := newDescriptors()
	data, err := layout.Store.Read(ctx, layout.Descriptors())
	if errors.Is(err, store.ErrNotFound) {
		return d, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read descriptors: %w", err)
	}
	var list []*Descriptor
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&list); err != nil {
		return nil, fmt.Errorf("failed to decode descriptors %s: %w", layout.Descriptors(), err)
	}
	for _, desc := range list {
		d.byPath[desc.Path] = desc
	}
	return d, nil
}

// descs returns the descriptor store, loading it on first use.
func (db *DB) descs(ctx context.Context) (*descriptorStore, error) {
	if db.descriptors == nil {
		d, err := loadDescriptors(ctx, db.Layout)
		if err != nil {
			return nil, err
		}
		db.descriptors = d
	}
	return db.descriptors, nil
}

// SaveDescriptors writes the store if anything changed since it was loaded.
// SaveIndex calls it too, so a mutation that moves or deletes a path carries
// its descriptors along without every command having to remember to.
func (db *DB) SaveDescriptors(ctx context.Context) error {
	d := db.descriptors
	if d == nil || !d.dirty {
		return nil
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(d.All()); err != nil {
		return fmt.Errorf("failed to encode descriptors: %w", err)
	}
	if err := db.Layout.Store.Write(ctx, db.Layout.Descriptors(), buf.Bytes()); err != nil {
		return err
	}
	d.dirty = false
	return nil
}

// hashBytes is the content hash a descriptor records to notice a stale
// description.
func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// fingerprint is what a descriptor for path is measured against: a file's
// bytes, or -- for a folder -- the names of what is directly inside it, since
// what a folder is FOR is affected by what it holds and not by what any one
// file in it says. "" when path does not exist.
func (db *DB) fingerprint(ctx context.Context, path string) string {
	full := storePath(path)
	info, err := db.Layout.Store.Stat(ctx, full)
	if err != nil {
		return ""
	}
	if !info.Dir {
		content, err := db.Layout.Store.Read(ctx, full)
		if err != nil {
			return ""
		}
		return hashBytes(content)
	}
	return hashBytes([]byte(strings.Join(db.dirEntries(ctx, path), "\n")))
}

// dirEntries lists a folder's direct children the way an overview should see
// them: no noise directories, no miner or coder bookkeeping, no dotfiles.
func (db *DB) dirEntries(ctx context.Context, dir string) []string {
	entries, err := db.Layout.Store.List(ctx, storePath(dir), false)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || (e.Dir && graphNoiseDirs[name]) {
			continue
		}
		if e.Dir {
			name += "/"
		}
		names = append(names, name)
	}
	return names
}

// kindOfPath decides what a path is: an explicit hint wins, then what is on
// disk, then how the name looks (a trailing slash, or no extension, is a
// folder) -- the last only for a planned path that does not exist yet.
func (db *DB) kindOfPath(ctx context.Context, path, hint string) string {
	if strings.Contains(path, ":") {
		if hint == model.KindType {
			return model.KindType
		}
		return model.KindFunc
	}
	if info, err := db.Layout.Store.Stat(ctx, storePath(path)); err == nil {
		if info.Dir {
			return model.KindDir
		}
		return model.KindFile
	}
	if hint == model.KindDir || hint == model.KindFile {
		return hint
	}
	if filepath.Ext(path) == "" {
		return model.KindDir
	}
	return model.KindFile
}

// resolveDescriptorRef turns a bare symbol name ("Run") into the "file:Name"
// ref the store works in, so a descriptor can be read or written by the name
// a node is known by, with no file or line number in hand -- the same thing
// `get function` and `update function` already do.
//
// A path that exists, or one somebody planned, always wins over a symbol of
// the same name; and a name that is nothing (no such node) is returned as it
// came, so a planned folder called "cmd" still works. A name defined in more
// than one file is refused with the "file:Name" forms to retry with, exactly
// as resolveNode does.
func (db *DB) resolveDescriptorRef(ctx context.Context, ref, hint string) (string, error) {
	if hint == model.KindDir || hint == model.KindFile || strings.ContainsAny(ref, ":/.") {
		return ref, nil
	}
	path := normalizePath(ref)
	if _, err := db.Layout.Store.Stat(ctx, storePath(path)); err == nil {
		return ref, nil
	}
	if descs, err := db.descs(ctx); err == nil && descs.Get(path) != nil {
		return ref, nil
	}
	node, err := db.resolveNode(ref)
	if err != nil {
		var ambiguous *model.AmbiguousError
		if errors.As(err, &ambiguous) {
			return "", err
		}
		return ref, nil
	}
	return normalizePath(node.FilePath) + ":" + node.Name, nil
}

// DescriptorOptions are the options of UpdateDescriptor.
type DescriptorOptions struct {
	// Kind says what an as-yet-nonexistent path is ("dir", "file", "func",
	// "type"); it is ignored where the disk or the ref already decides.
	Kind string
	// Confirm says the stored descriptor of ref is still right after ref
	// changed, without rewording it: it is fingerprinted again against what
	// is on disk now. text must then be empty.
	Confirm bool
}

// UpdateDescriptor records what ref is for.
//
// A folder or a file is stored, fingerprinted against what is on disk now. A
// symbol that already exists in the code gets its doc comment written --
// through UpdateLine/insertAfterLine, so it is history-recorded, blacklist-
// checked and revertible like any other edit -- and any planned entry for it
// is retired. A symbol that does not exist yet is stored as planned. See
// DescriptorOptions for the kind of a planned path and for confirming.
//
// The returned bool reports whether source code was changed, i.e. whether the
// caller must SaveIndex rather than only SaveDescriptors.
func (db *DB) UpdateDescriptor(ctx context.Context, ref, text string, opts DescriptorOptions) (desc *Descriptor, sourceChanged bool, err error) {
	if opts.Confirm {
		if strings.TrimSpace(text) != "" {
			return nil, false, fmt.Errorf("confirming keeps the descriptor of %s as it is: give no text", ref)
		}
		d, err := db.confirmDescriptor(ctx, ref)
		return d, false, err
	}
	hint := opts.Kind
	if ref, err = db.resolveDescriptorRef(ctx, ref, hint); err != nil {
		return nil, false, err
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil, false, fmt.Errorf("a descriptor cannot be empty -- say what %s is for", ref)
	}
	path := normalizePath(ref)
	if path == "" || path == "." {
		path = "."
	}
	if _, err := store.Clean(strings.SplitN(path, ":", 2)[0]); err != nil {
		return nil, false, err
	}
	descs, err := db.descs(ctx)
	if err != nil {
		return nil, false, err
	}

	kind := db.kindOfPath(ctx, path, hint)
	if kind == model.KindFunc || kind == model.KindType {
		file := path[:strings.LastIndex(path, ":")]
		name := path[strings.LastIndex(path, ":")+1:]
		if file == "" || name == "" {
			return nil, false, fmt.Errorf("a symbol is written file:Name, e.g. core/agent/run.go:Run -- got %q", ref)
		}
		if node, findErr := db.resolveNode(file + ":" + name); findErr == nil {
			if err := db.writeComment(ctx, node, text); err != nil {
				return nil, false, err
			}
			return &Descriptor{Path: path, Kind: node.Type, Text: text, Updated: time.Now()}, true, nil
		}
		d := &Descriptor{Path: path, Kind: kind, Text: text, Planned: true, Updated: time.Now()}
		descs.put(d)
		return d, false, nil
	}

	d := &Descriptor{Path: path, Kind: kind, Text: text, Updated: time.Now()}
	if fp := db.fingerprint(ctx, path); fp != "" {
		d.Hash = fp
	} else {
		d.Planned = true
	}
	descs.put(d)
	return d, false, nil
}

// DeleteDescriptor forgets a stored descriptor (and, for a folder or file,
// everything stored under it). A doc comment in source is left alone: this
// removes the store's entry, and deleting comments is DeleteComment' job.
func (db *DB) DeleteDescriptor(ctx context.Context, ref string) (int, error) {
	ref, err := db.resolveDescriptorRef(ctx, ref, "")
	if err != nil {
		return 0, err
	}
	descs, err := db.descs(ctx)
	if err != nil {
		return 0, err
	}
	before := len(descs.byPath)
	descs.drop(normalizePath(ref))
	return before - len(descs.byPath), nil
}

// Described is one path's descriptor as a reader sees it, wherever it came
// from.
type Described struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Text   string `json:"text,omitempty"`
	Status string `json:"status"`
	// Source is where Text lives: "comment" (a doc comment in code) or
	// "store" (the descriptor store). "" when there is no text.
	Source string `json:"source,omitempty"`
}

// GetDescriptor reports what ref is for and whether that can still be trusted.
func (db *DB) GetDescriptor(ctx context.Context, ref string) (Described, error) {
	ref, err := db.resolveDescriptorRef(ctx, ref, "")
	if err != nil {
		return Described{}, err
	}
	path := normalizePath(ref)
	descs, err := db.descs(ctx)
	if err != nil {
		return Described{}, err
	}
	kind := db.kindOfPath(ctx, path, "")
	out := Described{Path: path, Kind: kind, Status: model.StatusMissing}

	if kind == model.KindFunc || kind == model.KindType {
		file := path[:strings.LastIndex(path, ":")]
		name := path[strings.LastIndex(path, ":")+1:]
		if node, err := db.resolveNode(file + ":" + name); err == nil {
			out.Kind = node.Type
			if text := db.docComment(ctx, node); text != "" {
				out.Text, out.Source, out.Status = text, "comment", model.StatusOK
			} else if d := descs.Get(path); d != nil {
				// Planned, and since written -- but nobody has turned the plan
				// into a comment. The plan is still the best account there is;
				// it just needs promoting (a plain `update descriptor` does it).
				out.Text, out.Source, out.Status = d.Text, "store", model.StatusStale
			}
			return out, nil
		}
		if d := descs.Get(path); d != nil {
			out.Text, out.Source, out.Status = d.Text, "store", model.StatusPlanned
			return out, nil
		}
		return out, fmt.Errorf("%s is not in the code and nothing planned it", path)
	}

	d := descs.Get(path)
	if d == nil {
		if db.fingerprint(ctx, path) == "" {
			return out, fmt.Errorf("%s does not exist and nothing planned it", path)
		}
		return out, nil
	}
	out.Text, out.Source = d.Text, "store"
	switch fp := db.fingerprint(ctx, path); {
	case fp == "":
		out.Status = model.StatusPlanned
	case d.Planned || d.Hash != fp:
		// Planned but now present, or changed since it was written: what it
		// says may no longer be true. A design's plan that has just been
		// built is stale by the same logic -- somebody should look.
		out.Status = model.StatusStale
	default:
		out.Status = model.StatusOK
	}
	return out, nil
}

// confirmDescriptor re-fingerprints an existing descriptor against what is on
// disk now, saying "I looked, it is still right" without rewording it.
func (db *DB) confirmDescriptor(ctx context.Context, ref string) (*Descriptor, error) {
	path := normalizePath(ref)
	descs, err := db.descs(ctx)
	if err != nil {
		return nil, err
	}
	d := descs.Get(path)
	if d == nil {
		return nil, fmt.Errorf("%s has no stored descriptor to confirm", path)
	}
	fp := db.fingerprint(ctx, path)
	if fp == "" {
		return nil, fmt.Errorf("%s does not exist on disk, so there is nothing to confirm against", path)
	}
	d.Hash, d.Planned, d.Updated = fp, false, time.Now()
	descs.dirty = true
	return d, nil
}

// wantsKind reports whether the filter lets kind k through.
func wantsKind(f model.DescriptorFilter, k string) bool {
	if len(f.Kinds) == 0 {
		return true
	}
	for _, w := range f.Kinds {
		if w == k {
			return true
		}
	}
	return false
}

// wantsStatus reports whether the filter lets status s through.
func wantsStatus(f model.DescriptorFilter, s string) bool {
	if len(f.Statuses) == 0 {
		return true
	}
	for _, w := range f.Statuses {
		if w == s {
			return true
		}
	}
	return false
}

// ListDescriptor reports every folder, file and symbol in scope with its
// status, plus everything planned. It is what tells an onboarding pass what
// is left to describe (--missing) and a maintenance pass what has gone stale.
//
// Files come from the disk walk (FilePaths), not from the index: the index
// only knows files a grammar could parse, and a README or a Makefile is
// exactly the kind of file whose purpose is worth recording.
func (db *DB) ListDescriptor(ctx context.Context, filter model.DescriptorFilter) ([]Described, error) {
	descs, err := db.descs(ctx)
	if err != nil {
		return nil, err
	}
	root := normalizePath(filter.Root)
	if root == "" {
		root = "."
	}
	inScope := func(path string) bool {
		file := strings.SplitN(path, ":", 2)[0]
		return root == "." || underPath(file, root)
	}

	var out []Described
	seen := make(map[string]bool)
	add := func(d Described) {
		seen[d.Path] = true
		if inScope(d.Path) && wantsKind(filter, d.Kind) && wantsStatus(filter, d.Status) {
			out = append(out, d)
		}
	}

	dirs := map[string]bool{}
	for _, file := range db.describableFiles(ctx) {
		addAncestorDirs(dirs, file)
		d, err := db.GetDescriptor(ctx, file)
		if err != nil {
			continue
		}
		add(d)
	}
	for dir := range dirs {
		if d, err := db.GetDescriptor(ctx, dir); err == nil {
			add(d)
		}
	}
	if d, err := db.GetDescriptor(ctx, "."); err == nil {
		d.Path = "."
		add(d)
	}

	if wantsKind(filter, model.KindFunc) || wantsKind(filter, model.KindType) {
		db.hydrateAllNodes()
		for _, nodes := range db.nodes {
			for _, n := range nodes {
				if n.Type != model.KindFunc && n.Type != model.KindType {
					continue
				}
				if n.Scope != "" {
					continue // a nested symbol: the outline lists top-level ones
				}
				ref := normalizePath(n.FilePath) + ":" + n.Name
				if d, err := db.GetDescriptor(ctx, ref); err == nil {
					add(d)
				}
			}
		}
	}

	for _, d := range descs.All() {
		if seen[d.Path] {
			continue
		}
		desc, err := db.GetDescriptor(ctx, d.Path)
		if err != nil {
			continue
		}
		add(desc)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// notDescribable are the extensions of files that carry no prose worth a
// descriptor: media, fonts, archives, compiled artifacts, model weights,
// databases and source maps.
var notDescribable = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".bmp": true,
	".tiff": true, ".heic": true, ".svg": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	".eot": true, ".zip": true, ".gz": true, ".tgz": true, ".tar": true, ".bz2": true, ".xz": true,
	".7z": true, ".rar": true, ".mp3": true, ".wav": true, ".mp4": true, ".mov": true, ".avi": true,
	".webm": true, ".pdf": true, ".exe": true, ".dll": true, ".so": true, ".dylib": true, ".a": true,
	".o": true, ".bin": true, ".gguf": true, ".safetensors": true, ".onnx": true, ".pt": true,
	".wasm": true, ".class": true, ".jar": true, ".sqlite": true, ".db": true, ".map": true, ".lock": true,
	".sum": true, ".pyc": true,
}

// notDescribableNames are files that are generated or vendored by a tool and
// say nothing a person wrote.
var notDescribableNames = []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", ".min.js", ".min.css", "_templ.go", ".pb.go"}

// maxDescribableSize is the largest file worth describing: past it a file is
// data or generated output, and reading it to describe it is the wrong job.
const maxDescribableSize = 512 << 10

// graphNoiseFile reports whether a file is one an overview should not
// describe: anything under a noise directory or a dot-directory, a dotfile,
// and anything with no prose to describe (see notDescribable). FilePaths
// already applies the ignore set and .gitignore; this is the same extra
// strictness graphNoiseDirs applies to the graph view.
func (db *DB) graphNoiseFile(ctx context.Context, file string) bool {
	parts := strings.Split(file, "/")
	for _, part := range parts[:len(parts)-1] {
		if graphNoiseDirs[part] || strings.HasPrefix(part, ".") {
			return true
		}
	}
	base := parts[len(parts)-1]
	if strings.HasPrefix(base, ".") || notDescribable[strings.ToLower(filepath.Ext(base))] {
		return true
	}
	for _, suffix := range notDescribableNames {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	if info, err := db.Layout.Store.Stat(ctx, storePath(file)); err == nil && info.Size > maxDescribableSize {
		return true
	}
	return false
}

// dropDescriptors forgets what was said about a path that no longer exists.
// A failure to read the store is not worth failing a delete over: the entry
// would simply be reported as planned-but-absent until somebody looks.
func (db *DB) dropDescriptors(ctx context.Context, path string) {
	if descs, err := db.descs(ctx); err == nil {
		descs.drop(normalizePath(path))
	}
}

// describableFiles is every file of the project that is worth a descriptor:
// what FilePaths finds, minus what the ignore set and .gitignore already
// exclude, minus what carries no prose (media, lock files, generated code,
// anything huge). It needs no index -- it is a directory walk -- so it can
// answer "is there anything here to describe" for a project nobody has
// indexed.
func (db *DB) describableFiles(ctx context.Context) []string {
	var out []string
	for _, file := range db.filePaths(ctx) {
		file = filepath.ToSlash(file)
		if !db.graphNoiseFile(ctx, file) {
			out = append(out, file)
		}
	}
	return out
}

// addAncestorDirs records every ancestor directory of file, up to (but not
// including) the project root, in dirs -- slash-separated, matching
// describableFiles' own paths. Shared by Descriptors (which needs the
// full set to describe) and DB.Names("dir") (which needs it to list) so the
// walk-to-root logic exists exactly once.
func addAncestorDirs(dirs map[string]bool, file string) {
	for dir := filepath.ToSlash(filepath.Dir(file)); dir != "." && !dirs[dir]; dir = filepath.ToSlash(filepath.Dir(dir)) {
		dirs[dir] = true
	}
}

// Describable reports whether file (relative to the project) is one worth a
// descriptor -- the test describableFiles applies to every file it finds,
// for a caller that has one file in hand (an explorer deciding whether to show
// a status beside it).
func (db *DB) Describable(ctx context.Context, file string) bool {
	return !db.graphNoiseFile(ctx, filepath.ToSlash(file))
}
