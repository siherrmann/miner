package model

import (
	"strconv"

	gwmodel "github.com/siherrmann/graphWriter/model"
)

// The attributes a node, an edge or the whole of a graph of GetGraph and
// GetTree carries: the contract with every reader of the graph. Identity (ID)
// and the ends of an edge (From, To) are fields of the graphWriter model
// itself; everything else lives in its Attributes.
const (
	AttrName        = "name"        // node: the last path segment, or a symbol's own name
	AttrKind        = "kind"        // node: KindDir, KindFile or a symbol type ("func", "type", ...)
	AttrWeight      = "weight"      // node: its symbols (lines at GraphLevelSymbol); edge: its calls
	AttrExternal    = "external"    // node: "true" when it lies outside the viewed scope
	AttrApproximate = "approximate" // edge: "true" when it was guessed from an ambiguous name
	AttrInterface   = "interface"   // edge: the interface that explains an approximate edge
	AttrRoot        = "root"        // graph: the root it is drawn around
	AttrLevel       = "level"       // graph: its level (GraphLevelDir, ...)
	AttrParent      = "parent"      // tree node: the ID of the folder or file that holds it ("" for the root)
	AttrStatus      = "status"      // tree node: its descriptor status (StatusOK, ...)
)

// The levels of GetGraph (GraphFilter.Level).
const (
	GraphLevelDir    = "dir"
	GraphLevelFile   = "file"
	GraphLevelSymbol = "symbol"
)

// NodeName is the name attribute of a graph node.
func NodeName(n gwmodel.Node) string { return n.Attributes[AttrName] }

// NodeKind is the kind attribute of a graph node.
func NodeKind(n gwmodel.Node) string { return n.Attributes[AttrKind] }

// NodeWeight is the weight attribute of a graph node, 0 when absent or no
// number.
func NodeWeight(n gwmodel.Node) int { w, _ := strconv.Atoi(n.Attributes[AttrWeight]); return w }

// NodeExternal reports whether a graph node lies outside the viewed scope.
func NodeExternal(n gwmodel.Node) bool { return n.Attributes[AttrExternal] == "true" }

// EdgeWeight is the number of calls a graph edge stands for, 0 when absent or
// no number.
func EdgeWeight(e gwmodel.Edge) int { w, _ := strconv.Atoi(e.Attributes[AttrWeight]); return w }

// EdgeApproximate reports whether a graph edge was guessed from an ambiguous
// name rather than resolved.
func EdgeApproximate(e gwmodel.Edge) bool { return e.Attributes[AttrApproximate] == "true" }

// EdgeInterface is the interface that explains an approximate graph edge, ""
// if none.
func EdgeInterface(e gwmodel.Edge) string { return e.Attributes[AttrInterface] }

// GraphFilter selects the graph GetGraph returns.
//
// Validation tags: lst (get).
//
// Parameters:
//   - Root: the folder, file or file:Name the graph is drawn around ("" = the
//     project root).
//   - Level: dir (the folders directly inside Root), file (the files directly
//     inside Root) or symbol (the symbols of a file, or one symbol's callers
//     and callees).
type GraphFilter struct {
	Root  string `json:"root,omitempty" lst:"-"`
	Level string `json:"level" lst:"frmdir,file,symbol"`
}

// TreeFilter selects the tree GetTree returns.
//
// Validation tags: lst (get).
//
// Parameters:
//   - Root: the folder the tree starts at ("" = the project root).
//   - Depth: folder levels below Root (0 = Root and what sits in it, negative
//     = no limit).
//   - Symbols: the declarations of every file too.
type TreeFilter struct {
	Root    string `json:"root,omitempty" lst:"-"`
	Depth   int    `json:"depth,omitempty" lst:"-"`
	Symbols bool   `json:"symbols,omitempty" lst:"-"`
}
