package model

// Comment is the doc comment of a declaration, or with Batch the doc comments
// of several declarations of one file. Update fills Node (one declaration) or
// Done and NotFound (a batch).
//
// Validation tags: upd (write the doc comment).
//
// Parameters:
//   - Ref: the declaration (a bare name or file:Name), with Batch the file.
//   - Text: the comment, comment markers optional; with Batch one
//     "Name: text" per declaration, a line without a name continuing the text
//     above it.
type Comment struct {
	Ref      string   `json:"ref" upd:"min1"`
	Text     string   `json:"text" upd:"min1"`
	Batch    bool     `json:"batch,omitempty" upd:"-"`
	Node     *Node    `json:"node,omitempty"`
	Done     []string `json:"done,omitempty"`
	NotFound []string `json:"notFound,omitempty"`
}

// CommentOptions are the options of DeleteComment.
//
// Parameters:
//   - DocOnly: delete only the doc comments above declarations, keep those
//     inside function bodies.
type CommentOptions struct {
	DocOnly bool `json:"docOnly,omitempty"`
}

// CommentsDeleted is what DeleteComment did.
//
// Parameters:
//   - Scope: the declaration, file or folder the comments were removed from.
//   - Removed: how many comments were removed, from Files.
//   - Kept: how many comments were left because they are directives to a
//     tool (//go:build, //nolint, a shebang, ...), not words for a reader.
//   - Skipped: the protected (blacklisted) files that were left alone.
//   - Unreadable: the languages whose comments cannot be told from the text
//     around them.
type CommentsDeleted struct {
	Scope      string   `json:"scope"`
	Removed    int      `json:"removed"`
	Files      []string `json:"files"`
	Kept       int      `json:"kept"`
	Skipped    []string `json:"skipped,omitempty"`
	Unreadable []string `json:"unreadable,omitempty"`
}
