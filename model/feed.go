package model

// What only a model computes is handed in from outside: the rows, vectors and
// entities of the atoms. The atoms are the units of text the catalog holds,
// each known by its content hash.

// Row holds the token rows of one atom under a signature: Tokens[i] is the
// token of row i, Rows holds len(Tokens) rows of one width.
//
// Validation tags: cre (create).
type Row struct {
	Hash   string    `json:"hash" cre:"min1"`
	Head   string    `json:"head,omitempty" cre:"-"`
	Tokens []int32   `json:"tokens" cre:"min1"`
	Rows   []float32 `json:"rows" cre:"min1"`
}

// RowFilter selects the atoms of the row door: those of ListRow, OpenRow and
// the scope of the recall.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Sig: the signature of the model the rows are of; required with Pending.
//   - Pending: only the atoms without rows under Sig.
//   - Prefix: only the documents under this folder or path ("" = all).
//   - Dir: the folder of the project the catalog paths are relative to ("" =
//     the root); documents of the working tree are read from it.
//   - NoTests: leave out the documents of test files.
//   - SkipExt: leave out the documents with these extensions (".css").
//   - SkipPrefix: leave out the documents under these folders.
type RowFilter struct {
	Sig        string   `json:"sig,omitempty" lst:"rel(pending equtrue) => min1"`
	Pending    bool     `json:"pending,omitempty" lst:"-"`
	Prefix     string   `json:"prefix,omitempty" lst:"-"`
	Dir        string   `json:"dir,omitempty" lst:"-"`
	NoTests    bool     `json:"noTests,omitempty" lst:"-"`
	SkipExt    []string `json:"skipExt,omitempty" lst:"-"`
	SkipPrefix []string `json:"skipPrefix,omitempty" lst:"-"`
}

// Vector is the embedding of one atom.
//
// Validation tags: cre (create).
type Vector struct {
	Hash   string    `json:"hash" cre:"min1"`
	Values []float32 `json:"values" cre:"min1"`
}

// VectorFilter narrows ListVector (the atoms that wait for a vector) and
// DeleteVector.
//
// Validation tags: lst (list), del (delete).
//
// Parameters:
//   - Sig: the signature of the embedder that will compute the vectors.
//   - Dir: the folder of the project the catalog paths are relative to.
//   - Limit: the most atoms listed (0 = all).
//   - Keep (delete): the hashes whose vectors stay; nil drops every vector and
//     the signature, so the next CreateVector names a new one.
type VectorFilter struct {
	Sig   string   `json:"sig" lst:"min1"`
	Dir   string   `json:"dir,omitempty" lst:"-"`
	Limit int      `json:"limit,omitempty" lst:"min0"`
	Keep  []string `json:"keep,omitempty" del:"-"`
}

// Entity holds the entities an extractor found in one atom (none is an
// answer: the atom was read and holds no entity).
//
// Validation tags: cre (create).
type Entity struct {
	Hash  string `json:"hash" cre:"min1"`
	Spans []Span `json:"spans" cre:"-"`
}

// Span is one entity in the text of an atom: byte offsets [Start, End) into
// the text the atom was handed out with, the label and the probability.
type Span struct {
	Start int     `json:"start"`
	End   int     `json:"end"`
	Label string  `json:"label"`
	Score float32 `json:"score"`
}

// EntityFilter narrows ListEntity: the atoms that wait for entities.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Sig: the signature of the extractor in use.
//   - Dir and Limit: as in VectorFilter.
type EntityFilter struct {
	Sig   string `json:"sig" lst:"min1"`
	Dir   string `json:"dir,omitempty" lst:"-"`
	Limit int    `json:"limit,omitempty" lst:"min0"`
}

// AtomFilter narrows ListAtom.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Prefix: only the documents under this folder or path ("" = all).
//   - HeadOnly: only the documents under folders with the head flag on.
//   - Dir: the folder of the project the catalog paths are relative to.
//   - After and Limit page the list: the atoms after the one with this hash,
//     at most Limit (0 = all).
type AtomFilter struct {
	Prefix   string `json:"prefix,omitempty" lst:"-"`
	HeadOnly bool   `json:"headOnly,omitempty" lst:"-"`
	Dir      string `json:"dir,omitempty" lst:"-"`
	After    string `json:"after,omitempty" lst:"-"`
	Limit    int    `json:"limit,omitempty" lst:"min0"`
}

// UnitFilter selects the units ListUnit returns: what a reader is shown for
// the atoms.
//
// Validation tags: lst (list).
//
// Parameters:
//   - Hashes: the atoms, by hash, with Paths[i] the document of Hashes[i].
//   - Dir: the folder of the project the catalog paths are relative to.
//   - MaxChars: caps the text of a unit (0 = no cap).
type UnitFilter struct {
	Hashes   []string `json:"hashes" lst:"min1"`
	Paths    []string `json:"paths" lst:"min1"`
	Dir      string   `json:"dir,omitempty" lst:"-"`
	MaxChars int      `json:"maxChars,omitempty" lst:"min0"`
}

// Atom is one atom as the catalog holds it: its content hash, its text byte
// for byte and its place. ListAtom, ListVector and ListEntity return it.
//
// Parameters:
//   - Hash: the stable content hash, the identity under which the vector,
//     the entities and the memory head know the atom.
//   - Text: what a model reads: for vectors the bytes of the atom, for
//     entities its view (line breaks and tabs, in code the comment markers,
//     read as blanks; the offsets of the spans handed back to CreateEntity
//     are byte offsets into exactly this text).
//   - Path, Line, Heading: the catalog path of the first document that holds
//     the atom, its 1-based start line there (0: not known) and the nearest
//     Markdown heading above it.
//   - Test: the atom is of a test file.
type Atom struct {
	Hash    string `json:"hash"`
	Text    string `json:"text"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Heading string `json:"heading,omitempty"`
	Test    bool   `json:"test,omitempty"`
}

// RowAtom is an atom of ListRow with the head it is read under: the same text
// under another head reads differently and has rows of its own.
type RowAtom struct {
	Atom
	Head string `json:"head,omitempty"`
}

// Read is the text the model reads for the atom: the head, a line break, the
// atom.
func (a RowAtom) Read() string {
	if a.Head == "" {
		return a.Text
	}
	return a.Head + "\n" + a.Text
}

// Unit is what a reader is shown for atoms (ListUnit): the declaration or the
// passage that holds them.
//
// Parameters:
//   - Path, Line, Heading, Test: those of the document, as in Atom; Line is
//     the 1-based start line of Text.
//   - Cut: Text was capped at UnitFilter.MaxChars.
//   - Atoms: the indices of the atoms of the filter that this unit holds, in
//     the order given.
type Unit struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Heading string `json:"heading,omitempty"`
	Test    bool   `json:"test,omitempty"`
	Text    string `json:"text"`
	Cut     bool   `json:"cut,omitempty"`
	Atoms   []int  `json:"atoms"`
}

// VectorInfo is what GetVector reports of the stored vectors.
//
// Parameters:
//   - Sig, Dim: the signature of the embedder and the length of every vector.
//   - Sum: fingerprints the stored vectors (a sum over their hashes and
//     bytes, independent of the order or the batching they were stored in):
//     a changed sum means the retrieval index has to be rebuilt.
type VectorInfo struct {
	Sig string `json:"sig"`
	Dim int    `json:"dim"`
	Sum uint64 `json:"sum"`
}
