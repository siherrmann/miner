package model

import "testing"

func TestIndex_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"the whole project", &Index{}, true},
		{"a folder as documents", &Index{Folder: "docs", Pipeline: "knowledge", Rehash: true}, true},
		{"an unknown pipeline", &Index{Pipeline: "text"}, false},
	})
}
