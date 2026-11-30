package model

// The kinds of a descriptor: a folder, a file, or a symbol (a "func" or
// "type", matching Node.Type).
const (
	KindDir  = "dir"
	KindFile = "file"
	KindFunc = "func"
	KindType = "type"
)

// The states of a descriptor.
const (
	StatusOK      = "ok"      // described, and what it describes has not changed since
	StatusMissing = "missing" // exists, nothing says what it is for
	StatusStale   = "stale"   // described, but the file or folder changed after
	StatusPlanned = "planned" // described, but not on disk (yet)
)

// Descriptor says what one path of the project is for: a folder
// (core/agent), a file (core/agent/run.go) or a symbol (core/agent/run.go:Run,
// whose descriptor is its doc comment). Get and List fill Status and Source.
//
// Validation tags: cre (record Text for a path that has no descriptor yet; a
// path that is not on disk is recorded as planned, Kind says what it will
// be), upd (reword it with Text, or with Confirm keep it as it is after the
// path changed: Text is then empty).
//
// Parameters:
//   - Kind: dir, file, func or type; on create and update it names what a
//     planned path will be, elsewhere the disk or the ref decides.
//   - Status: ok, stale (the path changed since), planned or missing.
//   - Source: comment (a doc comment in code) or store (the descriptor store).
//   - Confirm (update): the descriptor is still right, fingerprint it again.
type Descriptor struct {
	Path   string `json:"path" cre:"min1" upd:"min1"`
	Kind   string `json:"kind,omitempty" cre:"max0 || frmdir,file,func,type" upd:"max0 || frmdir,file,func,type"`
	Text   string `json:"text" cre:"min1" upd:"rel(confirm equtrue) => max0"`
	Status string `json:"status,omitempty"`
	Source string `json:"source,omitempty"`

	// temporary
	Confirm bool `json:"confirm,omitempty" upd:"rel(text max0) => equtrue"`
}

// DescriptorFilter narrows ListDescriptor. The zero filter lists everything.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Root: only paths at or under this folder ("" = the whole project).
//   - Kinds: only these kinds (dir, file, func, type); nil = all.
//   - Statuses: only these statuses (ok, stale, planned, missing); nil = all.
type DescriptorFilter struct {
	Root     string   `json:"root,omitempty" lst:"-"`
	Kinds    []string `json:"kinds,omitempty" lst:"max0 || frmdir,file,func,type"`
	Statuses []string `json:"statuses,omitempty" lst:"max0 || frmok,stale,planned,missing"`
}
