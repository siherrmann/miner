package model

import "testing"

func TestFunction_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a ref and source", &Function{Ref: "Run", Source: "func Run() {}"}, true},
		{"no source", &Function{Ref: "Run"}, false},
		{"no ref", &Function{Source: "func Run() {}"}, false},
	})
}

func TestType_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a ref and source", &Type{Ref: "Box", Source: "type Box int"}, true},
		{"no source", &Type{Ref: "Box"}, false},
	})
}

func TestNameFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"every name", &NameFilter{}, true},
		{"a kind", &NameFilter{Kind: "file"}, true},
		{"names like one, at most three", &NameFilter{Like: "Helpr", Limit: 3}, true},
		{"a negative limit", &NameFilter{Limit: -1}, false},
	})
}

func TestVariableFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"a name", &VariableFilter{Name: "x"}, true},
		{"a name in a scope", &VariableFilter{Name: "x", Scope: "Run"}, true},
		{"no name", &VariableFilter{Scope: "Run"}, false},
	})
}
