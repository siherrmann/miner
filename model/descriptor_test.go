package model

import "testing"

func TestDescriptor_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a path and text", &Descriptor{Path: "core", Text: "The core."}, true},
		{"a planned file", &Descriptor{Path: "core/a.go", Kind: "file", Text: "A."}, true},
		{"no text", &Descriptor{Path: "core"}, false},
		{"an unknown kind", &Descriptor{Path: "core", Kind: "module", Text: "The core."}, false},
	})
}

func TestDescriptor_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"new text", &Descriptor{Path: "core", Text: "The core."}, true},
		{"a confirm", &Descriptor{Path: "core", Confirm: true}, true},
		{"text and a confirm", &Descriptor{Path: "core", Text: "The core.", Confirm: true}, false},
		{"neither", &Descriptor{Path: "core"}, false},
		{"no path", &Descriptor{Text: "The core."}, false},
		{"a planned kind", &Descriptor{Path: "core/a.go", Kind: "file", Text: "A."}, true},
		{"an unknown kind", &Descriptor{Path: "core", Kind: "module", Text: "The core."}, false},
	})
}

func TestDescriptorFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the zero filter", &DescriptorFilter{}, true},
		{"kinds and statuses", &DescriptorFilter{Root: "core", Kinds: []string{"dir", "func"}, Statuses: []string{"stale"}}, true},
		{"an unknown kind", &DescriptorFilter{Kinds: []string{"module"}}, false},
		{"an unknown status", &DescriptorFilter{Statuses: []string{"fresh"}}, false},
	})
}
