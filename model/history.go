package model

import (
	"time"

	"github.com/pmezard/go-difflib/difflib"
)

// Marker is a named point of the history: RevertMarker brings the project
// back to how it was there. Create and Get fill Seq.
//
// Validation tags: cre (create).
type Marker struct {
	Name string `json:"name" cre:"min1 && rex[^0-9]"`
	Seq  int64  `json:"seq,omitempty"`
}

// ChangeFilter narrows ListChange. The zero filter is the whole history.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Path: only the changes of this file (as source or destination).
//   - After: only the changes with a sequence number above it.
type ChangeFilter struct {
	Path  string `json:"path,omitempty" lst:"-"`
	After int64  `json:"after,omitempty" lst:"min0"`
}

// Status is what GetStatus reports about the project.
//
// Parameters:
//   - Indexed: the symbol index has been built.
//   - Head: the sequence number of the latest change (0: none recorded).
type Status struct {
	Indexed bool  `json:"indexed"`
	Head    int64 `json:"head"`
}

// ChangeOp is what kind of mutation a Change captured.
type ChangeOp string

// The ops a Change can carry.
const (
	OpCreate ChangeOp = "create"
	OpUpdate ChangeOp = "update"
	OpDelete ChangeOp = "delete"
	OpMove   ChangeOp = "move"
)

// Change is one change of the history, with the content immediately before
// and after (the journal itself only holds hashes). GetChange and ListChange
// return it, RevertChange takes it back.
//
// Every op carries both snapshots, even OpMove (whose bytes don't change), so
// the state at any point is one uniform lookup.
//
// Parameters:
//   - Path: the file the change applies to (its old path, for OpMove).
//   - DestPath: OpMove only, the new path.
//   - OldContent, NewContent: "" for OpCreate and OpDelete respectively.
//   - OldHash, NewHash: the blob hashes of the contents, "" where the file
//     did not exist.
//   - Note: the command that caused it, e.g. "update line 3-5".
//   - EventHash: the hash-chain link of the journal event.
type Change struct {
	Seq        int64     `json:"seq"`
	Op         ChangeOp  `json:"op"`
	Path       string    `json:"path"`
	DestPath   string    `json:"destPath,omitempty"`
	OldContent string    `json:"oldContent"`
	NewContent string    `json:"newContent"`
	OldHash    string    `json:"oldHash,omitempty"`
	NewHash    string    `json:"newHash,omitempty"`
	Note       string    `json:"note,omitempty"`
	Timestamp  time.Time `json:"time"`
	Actor      string    `json:"actor,omitempty"`
	EventHash  string    `json:"eventHash,omitempty"`
}

// Diff is the change as an additions/deletions count plus a unified-diff
// patch text: the one place the miner turns its before/after snapshots into a
// diff, so no caller redoes it. patch is "" when nothing changed; DestPath
// defaults to Path when empty.
func (c Change) Diff() (additions, deletions int, patch string) {
	destPath := c.DestPath
	if destPath == "" {
		destPath = c.Path
	}

	a := difflib.SplitLines(c.OldContent)
	b := difflib.SplitLines(c.NewContent)

	matcher := difflib.NewMatcher(a, b)
	for _, op := range matcher.GetOpCodes() {
		switch op.Tag {
		case 'r':
			deletions += op.I2 - op.I1
			additions += op.J2 - op.J1
		case 'd':
			deletions += op.I2 - op.I1
		case 'i':
			additions += op.J2 - op.J1
		}
	}

	if additions == 0 && deletions == 0 {
		return additions, deletions, ""
	}
	unified := difflib.UnifiedDiff{
		A:        a,
		B:        b,
		FromFile: c.Path,
		ToFile:   destPath,
		Context:  3,
	}
	patch, _ = difflib.GetUnifiedDiffString(unified)
	return additions, deletions, patch
}
