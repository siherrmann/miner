package model

// The search modes of Search.
const (
	SearchMeaning = "meaning"
	SearchCode    = "code"
	SearchFile    = "file"
	SearchRows    = "rows"
)

// Search is one search of the project, in one of four modes: meaning (the
// knowledge atoms by sense: BM25 and, with Vector, the vector search), code
// (the text of the code, grep-style), file (files by name, extension or glob)
// or rows (the curve selection over the token rows of the configured
// signature).
//
// Validation tags: lst (search).
//
// Parameters:
//   - Query: the question, pattern or file name (all modes but rows).
//   - Root: the folder searched (meaning, file).
//   - K: the atoms returned (meaning, rows; 0 = 10).
//   - Vector, VectorSig: the question vector and the signature of its embedder
//     (meaning).
//   - Regex, IgnoreCase, WholeWord, Context: the code search as in grep.
//   - Limit: the matches returned (code, file; 0 = all).
//   - Tokens, Rows: what the model read out of the question (rows).
type Search struct {
	Mode       string    `json:"mode" lst:"frmmeaning,code,file,rows"`
	Query      string    `json:"query,omitempty" lst:"rel(mode nfrrows) => min1"`
	Root       string    `json:"root,omitempty" lst:"-"`
	K          int       `json:"k,omitempty" lst:"min0"`
	Vector     []float32 `json:"vector,omitempty" lst:"-"`
	VectorSig  string    `json:"vectorSig,omitempty" lst:"rel(vector min1) => min1"`
	Regex      bool      `json:"regex,omitempty" lst:"-"`
	IgnoreCase bool      `json:"ignoreCase,omitempty" lst:"-"`
	WholeWord  bool      `json:"wholeWord,omitempty" lst:"-"`
	Context    int       `json:"context,omitempty" lst:"min0"`
	Limit      int       `json:"limit,omitempty" lst:"min0"`
	Tokens     []int32   `json:"tokens,omitempty" lst:"rel(mode equrows) => min1"`
	Rows       []float32 `json:"rows,omitempty" lst:"rel(mode equrows) => min1"`
}

// SearchResult is what Search found; the fields of its mode are set.
//
// Parameters:
//   - Hits: the atoms of a meaning or rows search, best first.
//   - Sig: the signature of the cloud a rows search searched.
//   - Dense: the meaning search used the vector search, not BM25 alone.
//   - Lines: the matching lines of a code search.
//   - Files: the files of a file search; Total how many matched before Limit.
type SearchResult struct {
	Mode  string    `json:"mode"`
	Hits  []Hit     `json:"hits,omitempty"`
	Sig   string    `json:"sig,omitempty"`
	Dense bool      `json:"dense,omitempty"`
	Lines []LineHit `json:"lines,omitempty"`
	Files []Entry   `json:"files,omitempty"`
	Total int       `json:"total,omitempty"`
}

// Hit is one atom a search found.
type Hit struct {
	Rank    int      `json:"rank"`
	Hash    string   `json:"hash,omitempty"`
	Path    string   `json:"path"`
	Line    int      `json:"line"`
	Heading string   `json:"heading,omitempty"`
	Test    bool     `json:"test,omitempty"`
	Score   float64  `json:"score,omitempty"`
	Why     []string `json:"why,omitempty"`
	Text    string   `json:"text"`
}

// LineHit is one matching line of a code search, with the lines around it
// when Search.Context asks for them.
type LineHit struct {
	Path   string   `json:"path"`
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

// Replace is a text replacement across the files of the project. Replace
// fills Count and Skipped.
//
// Validation tags: upd (replace).
//
// Parameters:
//   - Search: the literal text replaced.
//   - With: what it is replaced with.
//   - All: allow a replace across more than a handful of files, or of one
//     place inside a declaration (better edited by name).
//   - Count: how many places were replaced; Skipped the protected files left
//     alone.
type Replace struct {
	Search  string   `json:"search" upd:"min1"`
	With    string   `json:"with" upd:"-"`
	All     bool     `json:"all,omitempty" upd:"-"`
	Count   int      `json:"count,omitempty"`
	Skipped []string `json:"skipped,omitempty"`
}
