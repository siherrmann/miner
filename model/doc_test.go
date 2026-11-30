package model

import "testing"

func TestDoc_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a scope, an origin and atoms", &Doc{Scope: "tickets", Origin: "4711", Atoms: []DocAtom{{Text: "a"}}}, true},
		{"no origin", &Doc{Scope: "tickets"}, false},
		{"no scope", &Doc{Origin: "4711"}, false},
	})
}

func TestDoc_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a scope and an origin", &Doc{Scope: "tickets", Origin: "4711"}, true},
		{"no origin", &Doc{Scope: "tickets"}, false},
	})
}
