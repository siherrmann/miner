// Package model holds the types the parser produces and the symbol index
// stores: the nodes of the code graph, the edges between them and the imports
// of a file.
package model

// Node is an entity of the code graph: a function, a type, an interface, a
// field or a variable.
type Node struct {
	Type             string            // "func", "type", "interface", "kernel", "field", "variable"
	Name             string            // e.g. "Execute"
	FilePath         string            // file the node lives in
	Line             int               // starting line number
	EndLine          int               // ending line number of the block
	Scope            string            // name of the enclosing block or receiver type (e.g. "Execute"), "" at top level
	CommentStartLine int               // starting line number of the preceding comment, 0 if none
	CommentEndLine   int               // ending line number of the preceding comment, 0 if none
	Children         []*Node           // fields and variables declared in the block
	Metadata         map[string]string // further extracted facts ("Signature", a field's "Type", "InterfaceMethods")
}

// Edge is a relationship between nodes (a call). It names its ends instead of
// pointing at them, so a graph of edges has no pointer cycles when it is
// serialized.
type Edge struct {
	Source string // name of the source node
	Target string // name of the target node
	Type   string // e.g. "calls"

	// Qualifier is the "pkg" in a qualified call "pkg.Target(...)", captured
	// as written in the source -- "" for a bare call. It's what lets a
	// resolver (see db/resolve.go) tell "Target is whatever this file
	// imported as pkg" apart from "Target is some function named the same
	// thing somewhere in the project", instead of guessing.
	Qualifier string
}

// Import represents one import declaration in a file: the local name code
// in that file uses to refer to it (Alias) and the raw path/spec as
// written. Unlike Node, an import isn't a named graph entity with children
// or a body -- it's a per-file fact, indexed by file path (DB.Imports),
// used only to resolve calls back to where they actually came from.
type Import struct {
	Alias string `json:"alias,omitempty"` // local qualifier code uses ("fmt", an explicit alias, or the imported symbol's own name); "" for a side-effect-only import
	Path  string `json:"path"`            // raw import spec as written, language-specific shape (e.g. a Go import path, a JS module specifier)
	Line  int    `json:"line"`            // line of the declaration
}
