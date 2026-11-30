package model

// Recall is the configuration of the curve selection: the one signature and
// scope of rows the index keeps a cloud of. Get fills the state of the cloud.
//
// Validation tags: upd (configure).
//
// Parameters:
//   - Atoms, MissingRows: the atoms of the scope and how many of them have no
//     rows under Sig yet.
//   - MissingBackground: the rows of the background question are not handed
//     in; Background is then the question the model reads for them.
//   - Built, Current: the workspace holds a cloud of Sig and Scope, built from
//     the rows held now.
type Recall struct {
	Sig               string    `json:"sig" upd:"min1"`
	Scope             RowFilter `json:"scope" upd:"-"`
	Atoms             int       `json:"atoms,omitempty"`
	MissingRows       int       `json:"missingRows,omitempty"`
	MissingBackground bool      `json:"missingBackground,omitempty"`
	Background        string    `json:"background,omitempty"`
	Built             bool      `json:"built,omitempty"`
	Current           bool      `json:"current,omitempty"`
}

// Background is what the model of Sig read out of the background question,
// laid out like the rows of a question. Get fills Pending instead of the rows,
// and while they are pending Question, the text the model reads.
//
// Validation tags: cre (create).
type Background struct {
	Sig      string    `json:"sig" cre:"min1"`
	Tokens   []int32   `json:"tokens" cre:"min1"`
	Rows     []float32 `json:"rows" cre:"min1"`
	Pending  bool      `json:"pending,omitempty"`
	Question string    `json:"question,omitempty"`
}
