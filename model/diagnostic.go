package model

import "fmt"

// Diagnostic is one problem the grammar found in a file a mutation just
// wrote. A mutation writes what it was given and never refuses malformed
// content (a half-finished edit is a normal state); the diagnostics tell the
// caller to look at the file again.
type Diagnostic struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitempty"`
	Message string `json:"message"`
}

// String is the diagnostic as path:line: message, with the column when known.
func (d Diagnostic) String() string {
	if d.Column > 0 {
		return fmt.Sprintf("%s:%d:%d: %s", d.Path, d.Line, d.Column, d.Message)
	}
	return fmt.Sprintf("%s:%d: %s", d.Path, d.Line, d.Message)
}
