package model

// Doc is one source an application hands in, with its atoms in reading order,
// stored in a scope folder of the knowledge workspace.
//
// Validation tags: cre (create or replace), upd (the documents of a sync).
//
// Parameters:
//   - Scope: the folder of the workspace the document goes to.
//   - Origin: identifies the source inside the scope and survives re-ingests
//     ("tickets/4711"); slashes make folders.
//   - VectorSig, EntitySig: the signatures of the embedder and the extractor
//     that made the vectors and entities of the atoms (required when atoms
//     carry them).
type Doc struct {
	Scope     string            `json:"scope" cre:"min1" upd:"min1"`
	Origin    string            `json:"origin" cre:"min1" upd:"min1"`
	Atoms     []DocAtom         `json:"atoms" cre:"-" upd:"-"`
	Meta      map[string]string `json:"meta,omitempty" cre:"-" upd:"-"`
	VectorSig string            `json:"vectorSig,omitempty" cre:"-" upd:"-"`
	EntitySig string            `json:"entitySig,omitempty" cre:"-" upd:"-"`
}

// DocAtom is one unit of text of a Doc, with what a model found in it.
type DocAtom struct {
	Text     string            `json:"text"`
	Vector   []float32         `json:"vector,omitempty"`
	Entities []Span            `json:"entities,omitempty"`
	Meta     map[string]string `json:"meta,omitempty"`
}
