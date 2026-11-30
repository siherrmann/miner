// Package catalog is the transactional metadata store of the knowledge
// workspace: four tables, three of them truth (entry, blob, event) and one
// derived (link), plus the row tables of the entity graph, all in one bbolt
// file. See plans/knowledge-workspace.md, sections 10.2 and 10.6.
package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrNotFound is returned for a row that does not exist.
	ErrNotFound = errors.New("catalog: not found")
	// errExists is returned by InsertEntry for a row that is already there.
	errExists = errors.New("catalog: already exists")
	// errChain is returned when the event chain of a root is broken or was tampered with.
	errChain = errors.New("catalog: event chain broken")
)

// Entry kinds. There is nothing but folders and files; a root (workspace) is a
// folder with the empty path.
const (
	KindFolder = "folder"
	KindFile   = "file"
)

// Seal values of Entry.Seal / Entry.SealEff. An own value of "" inherits; an
// effective value is never "".
const (
	SealOpen   = "open"
	SealSealed = "sealed"
)

// Pipeline values.
const (
	PipelineNone      = "none"
	PipelineKnowledge = "knowledge"
	PipelineCode      = "code"
)

// AttrOrigin / OriginIngest: the entry is a document somebody handed in (core/ingest), not a file of
// the working tree. The folder scan leaves such entries alone: they are not on the disk, and a
// scan would take that for a deletion.
const (
	AttrOrigin   = "origin"
	OriginIngest = "ingest"
)

// Density levels of a folder (plan lazy-query-time-graph.md section 10). A level
// is additive: every level contains the ones before it.
//
//	struct  catalog, grammar entities, code edges, co-occurrence, communities (no model)
//	ents    + entities of running text from the entity model (gliner-x-base)
//	embed   + one vector per atom/chunk (handed in from outside) in the retrieval index
//
// The own level of a folder is the attribute AttrLevel of its entry; the
// effective level of a path is the one of its nearest ancestor that sets one
// (root default: LevelStruct). It is read when `index` runs, so it is not
// denormalized into the entries.
const (
	LevelStruct = "struct"
	LevelEnts   = "ents"
	LevelEmbed  = "embed"

	// AttrLevel is the Attrs key of a folder's own density level.
	AttrLevel = "level"

	// AttrHead is the Attrs key of a folder's own memory-head flag (HeadOn / HeadOff).
	// The head is not a level of the ladder above: it does not read more of the
	// text, it makes the decoding model itself know the folder's atoms (its
	// places, written by modelrunner into knowledge.HeadDirName; plans/knowledge-workspace.md section 13). The
	// effective flag of a path is the one of its nearest ancestor that sets one
	// (root default: off).
	AttrHead = "head"
	HeadOn   = "on"
	HeadOff  = "off"
)

// LevelRank orders the levels (struct 0, ents 1, embed 2); -1 for an unknown name.
func LevelRank(l string) int {
	switch l {
	case LevelStruct:
		return 0
	case LevelEnts:
		return 1
	case LevelEmbed:
		return 2
	}
	return -1
}

// Entry is one node of the tree: the root folder (Path ""), a folder or a file.
type Entry struct {
	Root string // root (workspace) id; one catalog can hold several
	Path string // slash separated, relative to the root, "" is the root itself
	Kind string // KindFolder or KindFile

	Blob    string // files: hash of the current bytes
	Size    int64  // files: size at the last hash (stat cache)
	Version string // files: the store's Version of the file at the last hash (stat cache, see store.Entry)

	Seal        string // own value: "", open, sealed
	SealEff     string // effective value (inherited), open or sealed
	Pipeline    string // own value: "", knowledge, code, none
	PipelineEff string // effective value, "" when nothing is set anywhere

	Attrs map[string]string // free attributes (seal_root, seal_seq, owner, ...)
}

// BlobRow is the registry row of one hash within a root.
type BlobRow struct {
	Root    string
	Hash    string
	Size    int64
	Mime    string
	Refs    int               // number of entries pointing at the hash
	Derived map[string]string // kind -> version/state of derived data
}

// Link is a derived, exact relation. Source is a span of a blob (so the link
// is shared by every path with the same bytes); the destination is an entry
// path, a blob address, or the raw text when unresolved.
type Link struct {
	Root      string
	Typ       string // contains, defines, calls, imports, supersedes, grant, ...
	SrcBlob   string
	Ord       int    // position within (Root, Typ, SrcBlob); assigned by ReplaceLinks
	SrcID     string // id of the source node within the blob ("" = whole blob)
	SrcStart  int    // byte offsets of the source span
	SrcEnd    int
	Dst       string
	DstKind   string // section, doc, entry, blob, name, ...
	Qualifier string
	Resolved  bool
	Attrs     map[string]string
}

// Event is one journal entry. Events of a root form a hash chain: Hash covers
// every field and PrevHash, so editing or deleting any past event is detected
// by Verify.
type Event struct {
	Root     string
	Seq      int64 // 1, 2, 3, ... per root, assigned by AppendEvent
	TS       int64 // unix nanoseconds
	Actor    string
	Op       string // add, update, delete, move, copy, seal, unseal, revert, ...
	Path     string
	Dest     string // move/copy target
	Blob     string // hash after the operation
	PrevBlob string // hash before the operation
	Payload  string // free text/JSON
	PrevHash string
	Hash     string
}

// EntryFilter narrows ScanEntries; empty fields match everything.
type EntryFilter struct {
	Kind        string
	Blob        string
	SealEff     string
	PipelineEff string
	Limit       int
}

// match reports whether e passes the filter.
func (f EntryFilter) match(e Entry) bool {
	return (f.Kind == "" || e.Kind == f.Kind) &&
		(f.Blob == "" || e.Blob == f.Blob) &&
		(f.SealEff == "" || e.SealEff == f.SealEff) &&
		(f.PipelineEff == "" || e.PipelineEff == f.PipelineEff)
}

// BlobFilter narrows ScanBlobs.
type BlobFilter struct {
	// DerivedKey, when set, keeps only rows whose Derived has the key
	// (DerivedVal "" = any value).
	DerivedKey string
	DerivedVal string
	// Orphans keeps only rows with Refs <= 0.
	Orphans bool
	Limit   int
}

// match reports whether b passes the filter.
func (f BlobFilter) match(b BlobRow) bool {
	if f.Orphans && b.Refs > 0 {
		return false
	}
	if f.DerivedKey != "" {
		v, ok := b.Derived[f.DerivedKey]
		if !ok || (f.DerivedVal != "" && v != f.DerivedVal) {
			return false
		}
	}
	return true
}

// LinkFilter narrows ScanLinks.
type LinkFilter struct {
	Typ      string
	SrcBlob  string
	Dst      string
	Resolved *bool
	Limit    int
}

// match reports whether l passes the filter.
func (f LinkFilter) match(l Link) bool {
	return (f.Typ == "" || l.Typ == f.Typ) &&
		(f.SrcBlob == "" || l.SrcBlob == f.SrcBlob) &&
		(f.Dst == "" || l.Dst == f.Dst) &&
		(f.Resolved == nil || l.Resolved == *f.Resolved)
}

// EventFilter narrows Events.
type EventFilter struct {
	FromSeq    int64  // seq >= FromSeq
	PathPrefix string // the log of a folder: events whose Path (or Dest) starts with it
	Op         string
	Limit      int
}

// match reports whether e passes the filter.
func (f EventFilter) match(e Event) bool {
	if e.Seq < f.FromSeq {
		return false
	}
	if f.Op != "" && e.Op != f.Op {
		return false
	}
	if f.PathPrefix != "" && !strings.HasPrefix(e.Path, f.PathPrefix) && !strings.HasPrefix(e.Dest, f.PathPrefix) {
		return false
	}
	return true
}

// computeHash is the hash of e over every field except Hash itself. AppendEvent
// and Verify use it, so the chain definition lives in one place.
func computeHash(e Event) string {
	b, _ := json.Marshal([]any{e.Root, e.Seq, e.TS, e.Actor, e.Op, e.Path, e.Dest, e.Blob, e.PrevBlob, e.Payload, e.PrevHash})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// chain fills the chain fields of e given the previous event of the same root
// (zero Event with Seq 0 for the first one).
func chain(e Event, prev Event, now int64) Event {
	e.Seq = prev.Seq + 1
	e.PrevHash = prev.Hash
	if e.TS == 0 {
		e.TS = now
	}
	e.Hash = computeHash(e)
	return e
}

// verifyChain checks that events (ascending, consecutive, starting at
// events[0].Seq) form an unbroken chain. If the first event has Seq 1 its
// PrevHash must be empty.
func verifyChain(events []Event) error {
	for i, e := range events {
		if computeHash(e) != e.Hash {
			return fmt.Errorf("%w: event #%d was modified (hash mismatch)", errChain, e.Seq)
		}
		if i == 0 {
			if e.Seq == 1 && e.PrevHash != "" {
				return fmt.Errorf("%w: event #1 has a predecessor", errChain)
			}
			continue
		}
		p := events[i-1]
		if e.Seq != p.Seq+1 {
			return fmt.Errorf("%w: gap or reorder between #%d and #%d (an event was removed or inserted)", errChain, p.Seq, e.Seq)
		}
		if e.PrevHash != p.Hash {
			return fmt.Errorf("%w: event #%d does not follow #%d", errChain, e.Seq, p.Seq)
		}
	}
	return nil
}

// Verify reads the whole journal of root and checks the chain. It returns the
// number of events checked.
func Verify(ctx context.Context, c *Catalog, root string) (int, error) {
	var evs []Event
	err := c.View(ctx, func(tx *Tx) error {
		var err error
		evs, err = tx.Events(root, EventFilter{})
		return err
	})
	if err != nil {
		return 0, err
	}
	if len(evs) > 0 && evs[0].Seq != 1 {
		return len(evs), fmt.Errorf("%w: journal starts at #%d, earlier events are missing", errChain, evs[0].Seq)
	}
	return len(evs), verifyChain(evs)
}

// Parent returns the parent folder path ("" for a top-level name and for the
// root itself).
func Parent(path string) string {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return ""
	}
	return path[:i]
}

// Base returns the last path element.
func Base(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

// Ancestors returns the folder paths from the root ("") down to the parent of
// path.
func Ancestors(path string) []string {
	out := []string{""}
	if path == "" {
		return nil
	}
	for i := 0; i < len(path); i++ {
		if path[i] == '/' {
			out = append(out, path[:i])
		}
	}
	return out
}
