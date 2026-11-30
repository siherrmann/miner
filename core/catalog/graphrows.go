package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Origin of an entity or a mention: derived by the miner's grammar (exact,
// score 1) or predicted by a model (score = the model's probability).
const (
	OriginGrammar = "grammar"
	OriginModel   = "model"
)

// Entity is the registry row of one normalized entity key within a root. The
// counters are functions of the live mention sets and the alias table, kept
// incrementally by the graph layer (retract subtracts, derive adds).
type Entity struct {
	Key     string         `json:"k"`
	Name    string         `json:"n"`           // display name: the most frequent spelling is not tracked, the first one seen is kept
	Typ     string         `json:"t,omitempty"` // dominant type (see Types)
	Origin  string         `json:"o"`           // grammar if any grammar mention exists, else model
	Atoms   int            `json:"a"`           // atoms (windows counted per mention) mentioning it
	Blobs   int            `json:"b"`           // distinct blobs mentioning it
	Score   float64        `json:"s,omitempty"` // sum of mention scores (mean confidence = Score/Atoms)
	Types   map[string]int `json:"ty,omitempty"`
	Grammar int            `json:"g,omitempty"` // number of grammar mentions (decides Origin)
	Aliases []string       `json:"al,omitempty"`
}

// Mention is one occurrence of an entity in a blob: a byte span of the blob
// (Raw is the text as written there), the atom and the co-occurrence window it
// belongs to.
type Mention struct {
	Atom   int     `json:"a"`
	Window int     `json:"w"`
	Start  int     `json:"s"`
	End    int     `json:"e"`
	Key    string  `json:"k"` // normalized key before the alias table is applied
	Raw    string  `json:"r"`
	Typ    string  `json:"t,omitempty"`
	Score  float32 `json:"c"`
	Origin string  `json:"o"`
}

// AtomRef locates one atom of a blob: the byte range and the hash of its text
// (the cache key of model results).
type AtomRef struct {
	Start int    `json:"s"`
	End   int    `json:"e"`
	Hash  string `json:"h"`
	Win   int    `json:"w,omitempty"` // co-occurrence window of the atom (what completing a set with a model needs)
}

// The exact edges the deterministic parsers find (the channel next to the
// co-occurrence graph, never mixed with it).
const (
	EdgeContains = "contains" // a section holds a section
	EdgeCalls    = "calls"    // a declared function calls a name (Qual = the qualifier as written)
	EdgeImports  = "imports"  // the file imports a package (Dst = the path as written, Qual = the local alias)
	EdgeDefines  = "defines"  // the file declares a symbol (Dst = its name, Qual = its type)
)

// Edge is one exact relation found in a blob. Src/Dst are entity keys for
// contains and names as written in the source for the code kinds (their
// resolution needs the other files and happens when the retrieval index is
// built). Start/End is the byte range the relation belongs to: the section, the
// declaration.
type Edge struct {
	Typ   string `json:"t"`
	Src   string `json:"s,omitempty"`
	Dst   string `json:"d"`
	Qual  string `json:"q,omitempty"`
	Start int    `json:"b"`
	End   int    `json:"e"`
}

// MentionSet is everything derived for one blob hash by the entity pipeline.
type MentionSet struct {
	Root     string    `json:"-"`
	Blob     string    `json:"-"`
	Version  string    `json:"v"`           // pipeline version (atomizer, grammar, model signature)
	Path     string    `json:"p,omitempty"` // a path of the blob at derive time (diagnostics only)
	Atoms    []AtomRef `json:"at"`
	Mentions []Mention `json:"m"`
	// Chunks are the units retrieval reads when they are not the atoms: the
	// declarations of a source file (atoms of code are only its comments). Empty
	// means the atoms are the chunks.
	Chunks []AtomRef `json:"ch,omitempty"`
	Edges  []Edge    `json:"x,omitempty"`
}

// GetEntity reads one entity row.
func GetEntity(tx *Tx, root, key string) (Entity, error) {
	raw, err := tx.GetRow(root, TableEntity, key)
	if err != nil {
		return Entity{}, err
	}
	var e Entity
	if err := json.Unmarshal(raw, &e); err != nil {
		return Entity{}, fmt.Errorf("catalog: decode entity %q: %w", key, err)
	}
	return e, nil
}

// PutEntity upserts an entity row.
func PutEntity(tx *Tx, root string, e Entity) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("catalog: encode entity %q: %w", e.Key, err)
	}
	return tx.PutRow(root, TableEntity, e.Key, raw)
}

// GetMentions reads the mention set of a blob hash (ErrNotFound if none).
func GetMentions(tx *Tx, root, blob string) (MentionSet, error) {
	raw, err := tx.GetRow(root, TableMention, blob)
	if err != nil {
		return MentionSet{}, err
	}
	m := MentionSet{Root: root, Blob: blob}
	if err := json.Unmarshal(raw, &m); err != nil {
		return MentionSet{}, fmt.Errorf("catalog: decode mentions of %s: %w", blob, err)
	}
	return m, nil
}

// PutMentions stores the mention set of m.Blob.
func PutMentions(tx *Tx, root string, m MentionSet) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("catalog: encode mentions of %s: %w", m.Blob, err)
	}
	return tx.PutRow(root, TableMention, m.Blob, raw)
}

// ScanAliases returns the whole alias table of a root as alias -> canonical.
func ScanAliases(tx *Tx, root string) (map[string]string, error) {
	rows, err := tx.ScanRows(root, TableAlias, RowFilter{})
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(rows))
	for _, r := range rows {
		m[r.Key] = string(r.Val)
	}
	return m, nil
}

// GetMeta reads a facet of the scope ("" if absent).
func GetMeta(tx *Tx, root, key string) (string, error) {
	raw, err := tx.GetRow(root, TableMeta, key)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return string(raw), err
}

// PutMeta writes a facet of the scope.
func PutMeta(tx *Tx, root, key, val string) error {
	return tx.PutRow(root, TableMeta, key, []byte(val))
}
