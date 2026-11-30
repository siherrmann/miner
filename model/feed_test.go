package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRow_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"tokens and rows", &Row{Hash: "h", Tokens: []int32{1}, Rows: []float32{1, 2}}, true},
		{"no tokens", &Row{Hash: "h", Rows: []float32{1}}, false},
		{"no rows", &Row{Hash: "h", Tokens: []int32{1}}, false},
		{"no hash", &Row{Tokens: []int32{1}, Rows: []float32{1}}, false},
	})
}

func TestRowFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"every atom", &RowFilter{}, true},
		{"the pending ones of a signature", &RowFilter{Sig: "s", Pending: true, Prefix: "docs", NoTests: true}, true},
		{"pending without a signature", &RowFilter{Pending: true}, false},
	})
}

func TestVector_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a hash and values", &Vector{Hash: "h", Values: []float32{1}}, true},
		{"no values", &Vector{Hash: "h"}, false},
		{"no hash", &Vector{Values: []float32{1}}, false},
	})
}

func TestVectorFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"a signature", &VectorFilter{Sig: "s", Limit: 5}, true},
		{"no signature", &VectorFilter{}, false},
		{"a negative limit", &VectorFilter{Sig: "s", Limit: -1}, false},
	})
}

func TestVectorFilter_ValidateDelete(t *testing.T) {
	checkValid(t, TagDelete, []validCase{
		{"every vector", &VectorFilter{}, true},
		{"the ones kept", &VectorFilter{Keep: []string{"h"}}, true},
	})
}

func TestEntity_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"spans", &Entity{Hash: "h", Spans: []Span{{End: 1, Label: "x"}}}, true},
		{"read, none found", &Entity{Hash: "h", Spans: []Span{}}, true},
		{"no hash", &Entity{}, false},
	})
}

func TestEntityFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"a signature", &EntityFilter{Sig: "s"}, true},
		{"no signature", &EntityFilter{}, false},
	})
}

func TestAtomFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"every atom", &AtomFilter{}, true},
		{"a page of the head", &AtomFilter{HeadOnly: true, After: "h", Limit: 10}, true},
		{"a negative limit", &AtomFilter{Limit: -1}, false},
	})
}

func TestUnitFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"atoms", &UnitFilter{Hashes: []string{"h"}, Paths: []string{"a.go"}, MaxChars: 100}, true},
		{"no atoms", &UnitFilter{}, false},
		{"a negative cap", &UnitFilter{Hashes: []string{"h"}, Paths: []string{"a.go"}, MaxChars: -1}, false},
	})
}

func TestRowAtom_Read(t *testing.T) {
	a := RowAtom{Atom: Atom{Hash: "h", Text: "Der Mieter zahlt."}}
	t.Run("without head it is the atom", func(t *testing.T) {
		assert.Equal(t, "Der Mieter zahlt.", a.Read())
	})
	t.Run("the head, a line break, the atom", func(t *testing.T) {
		a.Head = "## Pflichten"
		assert.Equal(t, "## Pflichten\nDer Mieter zahlt.", a.Read())
	})
}
