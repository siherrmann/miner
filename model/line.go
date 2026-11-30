package model

// Line is a range of lines of a file (1-based, inclusive) and its text.
//
// Validation tags: cre (insert Text after line After, 0 = at the top), upd
// (replace the lines Start..End with Text).
type Line struct {
	Path  string `json:"path" cre:"min1" upd:"min1"`
	After int    `json:"after,omitempty" cre:"min0"`
	Start int    `json:"start" upd:"min1"`
	End   int    `json:"end" upd:"min$start"`
	Text  string `json:"text" cre:"min1" upd:"-"`
}
