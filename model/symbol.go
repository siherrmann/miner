package model

// Function is a function or method of the project: Ref names it (a bare
// name, or file:Name to pick one of several), Source is its whole declaration.
// Get, Update and Move fill Node, the declaration as the index holds it.
//
// Validation tags: upd (replace the declaration with Source).
type Function struct {
	Ref    string `json:"ref" upd:"min1"`
	Source string `json:"source" upd:"min1"`
	Node   *Node  `json:"node,omitempty"`
}

// Type is a type of the project, like Function.
//
// Validation tags: upd (replace the declaration with Source).
type Type struct {
	Ref    string `json:"ref" upd:"min1"`
	Source string `json:"source" upd:"min1"`
	Node   *Node  `json:"node,omitempty"`
}

// NameFilter narrows ListName.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Kind: "" every declared name; a node type (func, type, interface, ...)
//     the names of that type; file every file of the project; indexed the
//     files the graph covers; dir every folder that holds a describable file.
//   - Like: only the declared names close to it, closest first (the same
//     ignoring case, one containing the other, or a few typos away): what a
//     failed lookup offers as "did you mean". With Like, Kind is a node type.
//   - Limit: the most names listed (0 = all).
type NameFilter struct {
	Kind  string `json:"kind,omitempty" lst:"-"`
	Like  string `json:"like,omitempty" lst:"-"`
	Limit int    `json:"limit,omitempty" lst:"min0"`
}

// VariableFilter narrows ListVariable.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Name: the variable name.
//   - Scope: only those declared in this function ("" = all).
type VariableFilter struct {
	Name  string `json:"name" lst:"min1"`
	Scope string `json:"scope,omitempty" lst:"-"`
}

// Caller is one function that calls the target of ListCaller, with where it
// is (FilePath "" and Line 0 when no declaration of that name is indexed).
type Caller struct {
	Name     string `json:"name"`
	FilePath string `json:"filePath,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// CallerList is what ListCaller found.
//
// Call edges hold bare names, not files, so the list belongs to every
// function of that name: Locations says how many files declare it, and
// Interface, when set, says that is by design -- several types implement one
// interface's method of this name (Implementors), and a caller reaches
// whichever of them the value at the call site is.
//
// Parameters:
//   - Target: the declaration the ref named, nil when a bare name names none
//     or several.
//   - Name: the bare name the call edges hold.
//   - Locations: the files that declare Name.
type CallerList struct {
	Target       *Node    `json:"target,omitempty"`
	Name         string   `json:"name"`
	Callers      []Caller `json:"callers"`
	Locations    []string `json:"locations,omitempty"`
	Interface    string   `json:"interface,omitempty"`
	Implementors []string `json:"implementors,omitempty"`
}

// Callee is one function a function calls; FilePath is empty for one outside
// the project.
type Callee struct {
	Name      string `json:"name"`
	Qualifier string `json:"qualifier,omitempty"`
	FilePath  string `json:"filePath,omitempty"`
	Line      int    `json:"line,omitempty"`
}

// CalleeList is what ListCallee found: the distinct functions Name calls, in
// name order.
type CalleeList struct {
	Name    string   `json:"name"`
	Callees []Callee `json:"callees"`
}

// MethodList is what ListMethod found. Methods are matched by the bare name
// of their receiver, so when Locations holds more than one file the type is
// declared in several and the methods may belong to any of them.
type MethodList struct {
	Type      string   `json:"type"`
	Methods   []*Node  `json:"methods"`
	Locations []string `json:"locations,omitempty"`
}

// Implementation is what ListImplementation and GetImplementation found for
// an interface: its method names and the files that declare it (more than
// one: checked against whichever matched first). Without a type, Types are
// the types that fulfill it; with one (Type), Missing are the methods that
// type lacks.
type Implementation struct {
	Interface string   `json:"interface"`
	Type      string   `json:"type,omitempty"`
	Methods   []string `json:"methods"`
	Locations []string `json:"locations,omitempty"`
	Types     []string `json:"types,omitempty"`
	Missing   []string `json:"missing,omitempty"`
}

// Importer is one import of a package by a file.
type Importer struct {
	FilePath string `json:"filePath"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
}

// Symbol is one top-level declaration of a file, as ListSymbol lists them:
// enough to answer "what does this file declare" without reading its source.
//
// Parameters:
//   - Type: the node type ("func", "type", "kernel", ...).
//   - Scope: the enclosing block, for a method its receiver type.
//   - DocComment: the first line of its doc comment, markers stripped.
type Symbol struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	Scope      string `json:"scope,omitempty"`
	Line       int    `json:"line"`
	EndLine    int    `json:"endLine"`
	DocComment string `json:"docComment,omitempty"`
}
