package model

import "testing"

func TestRecall_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a signature and a scope", &Recall{Sig: "s", Scope: RowFilter{Prefix: "docs"}}, true},
		{"no signature", &Recall{}, false},
	})
}

func TestBackground_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"tokens and rows", &Background{Sig: "s", Tokens: []int32{1}, Rows: []float32{1}}, true},
		{"no rows", &Background{Sig: "s", Tokens: []int32{1}}, false},
		{"no signature", &Background{Tokens: []int32{1}, Rows: []float32{1}}, false},
	})
}
