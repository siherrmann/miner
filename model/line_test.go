package model

import "testing"

func TestLine_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"text at the top", &Line{Path: "a.go", Text: "x"}, true},
		{"text after a line", &Line{Path: "a.go", After: 3, Text: "x"}, true},
		{"no text", &Line{Path: "a.go"}, false},
		{"a negative line", &Line{Path: "a.go", After: -1, Text: "x"}, false},
		{"no path", &Line{Text: "x"}, false},
	})
}

func TestLine_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"one line", &Line{Path: "a.go", Start: 2, End: 2, Text: "x"}, true},
		{"a range emptied", &Line{Path: "a.go", Start: 1, End: 3}, true},
		{"line 0", &Line{Path: "a.go", End: 1}, false},
		{"an end before the start", &Line{Path: "a.go", Start: 3, End: 2}, false},
	})
}
