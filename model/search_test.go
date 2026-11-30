package model

import "testing"

func TestSearch_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"a meaning search", &Search{Mode: SearchMeaning, Query: "rent"}, true},
		{"a meaning search with its vector", &Search{Mode: SearchMeaning, Query: "rent", Vector: []float32{1}, VectorSig: "e"}, true},
		{"a code search with context", &Search{Mode: SearchCode, Query: "func", Context: 2, Limit: 5}, true},
		{"a rows search", &Search{Mode: SearchRows, Tokens: []int32{1}, Rows: []float32{1}}, true},
		{"no mode", &Search{Query: "rent"}, false},
		{"an unknown mode", &Search{Mode: "sense", Query: "rent"}, false},
		{"no query", &Search{Mode: SearchFile}, false},
		{"a vector without its signature", &Search{Mode: SearchMeaning, Query: "rent", Vector: []float32{1}}, false},
		{"a rows search without rows", &Search{Mode: SearchRows, Tokens: []int32{1}}, false},
		{"a negative limit", &Search{Mode: SearchCode, Query: "func", Limit: -1}, false},
	})
}

func TestReplace_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a text and its replacement", &Replace{Search: "a", With: "b"}, true},
		{"a text removed", &Replace{Search: "a"}, true},
		{"no text", &Replace{With: "b"}, false},
	})
}
