package model

// The seal values of File.Seal and Folder.Seal.
const (
	// SealSealed makes the path read-only: every mutation refuses it.
	SealSealed = "sealed"
	// SealOpen lifts a seal of the path itself, or keeps an open path open
	// whatever its folder later becomes.
	SealOpen = "open"
	// SealInherit drops the path's own value: it is sealed when its folder
	// is. A sealed path is refused, only SealOpen lifts a seal.
	SealInherit = "inherit"
)

// File is a file of the project: its store path, its content and its seal.
// Get and List fill Size and Describable; Content only Get and Create.
//
// Validation tags: cre (create the file with Content), upd (replace its
// content with Content, or with Seal set change its seal instead: Content is
// then empty).
//
// Parameters:
//   - Seal: sealed (every command that would change the file refuses), open
//     (lifts a seal inherited from a folder) or inherit (drops the file's own
//     seal).
//   - Describable: the file belongs in the code graph and can carry a
//     descriptor (not a lock file, a binary or generated output).
//   - Force (create): replace a file that is already there; what was in it is
//     kept in the history.
type File struct {
	Path        string `json:"path" cre:"min1" upd:"min1"`
	Content     string `json:"content,omitempty" cre:"-" upd:"rel(seal min1) => max0"`
	Seal        string `json:"seal,omitempty" upd:"max0 || frmsealed,open,inherit"`
	Size        int64  `json:"size,omitempty"`
	Describable bool   `json:"describable,omitempty"`

	// temporary
	Force bool `json:"force,omitempty" cre:"-"`
}

// FileFilter narrows ListFile.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Folder: the store path of the folder to list ("" = the project root).
//   - Recursive: the files below Folder too, not only those directly in it.
//   - All: every file the store holds; without it the files the index rules
//     leave out (the default skipped folders, .gitignore, .minerignore) are
//     left out here too.
type FileFilter struct {
	Folder    string `json:"folder,omitempty" lst:"-"`
	Recursive bool   `json:"recursive,omitempty" lst:"-"`
	All       bool   `json:"all,omitempty" lst:"-"`
}

// MoveOptions are the options of MoveFile and MoveFolder.
//
// Parameters:
//   - Force: replace a destination that exists (it is deleted first, in the
//     history, so it can be reverted).
//   - UpdateRefs: rewrite the references of other files to the old path
//     (relative imports), best effort.
type MoveOptions struct {
	Force      bool `json:"force,omitempty"`
	UpdateRefs bool `json:"updateRefs,omitempty"`
}

// CopyOptions are the options of CopyFile and CopyFolder.
//
// Parameters:
//   - Force: replace a destination that exists (what was there is kept in the
//     history).
type CopyOptions struct {
	Force bool `json:"force,omitempty"`
}
