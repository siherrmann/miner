package model

import "testing"

func TestComment_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a comment", &Comment{Ref: "Run", Text: "Run runs."}, true},
		{"a batch", &Comment{Ref: "a.go", Text: "Run: Run runs.", Batch: true}, true},
		{"no text", &Comment{Ref: "Run"}, false},
		{"no ref", &Comment{Text: "Run runs."}, false},
	})
}
