package model

// Folder is a folder of the project and its attributes: the seal, the density
// level (which knowledge layers index derives), the pipeline (how its files
// are read) and the memory-head flag. Seal, Level, Pipeline and Head are the
// folder's own values ("" = none of its own); the Effective ones are what it
// has, from itself or a folder above. Get fills Entries.
//
// Validation tags: cre (create the folder with its parents), upd (change the
// attributes that are set, at least one: "" leaves one as it is, inherit drops
// the folder's own value).
//
// Parameters:
//   - Seal: sealed, open or inherit.
//   - Level: struct, ents, embed or inherit.
//   - Pipeline: knowledge, code, none or inherit.
//   - Head: on, off or inherit.
type Folder struct {
	Path              string  `json:"path" cre:"min1" upd:"rel(seal min1) || rel(level min1) || rel(pipeline min1) || rel(head min1)"`
	Seal              string  `json:"seal,omitempty" upd:"max0 || frmsealed,open,inherit"`
	Level             string  `json:"level,omitempty" upd:"max0 || frmstruct,ents,embed,inherit"`
	Pipeline          string  `json:"pipeline,omitempty" upd:"max0 || frmknowledge,code,none,inherit"`
	Head              string  `json:"head,omitempty" upd:"max0 || frmon,off,inherit"`
	LevelEffective    string  `json:"levelEffective"`
	PipelineEffective string  `json:"pipelineEffective"`
	Entries           []Entry `json:"entries,omitempty"`
}

// Entry is one entry of a folder: a file with its size or a folder with the
// number of entries it holds.
//
// Parameters:
//   - Children: with FolderOptions.Recursive the entries of a folder, in the
//     order of Folder.Entries.
//   - Skipped: a noise folder (a dependency cache, build output, VCS
//     internals) that a recursive read did not descend into.
type Entry struct {
	Path     string  `json:"path"`
	Dir      bool    `json:"dir,omitempty"`
	Size     int64   `json:"size,omitempty"`
	Items    int     `json:"items,omitempty"`
	Skipped  bool    `json:"skipped,omitempty"`
	Children []Entry `json:"children,omitempty"`
}

// FolderOptions are the options of GetFolder.
//
// Parameters:
//   - Recursive: the whole tree below the folder, each folder's entries as
//     its Children; noise folders (node_modules, .git, vendor, ...) are
//     listed but not descended into.
//   - All: with Recursive, descend into the noise folders too.
type FolderOptions struct {
	Recursive bool `json:"recursive,omitempty"`
	All       bool `json:"all,omitempty"`
}

// FolderFilter narrows ListFolder: the folders the knowledge workspace knows,
// with their attributes.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Root: only the folder at or below this store path ("" = all).
//   - Own: only the folders that set an attribute of their own.
type FolderFilter struct {
	Root string `json:"root,omitempty" lst:"-"`
	Own  bool   `json:"own,omitempty" lst:"-"`
}
