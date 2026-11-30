package model

import "testing"

func TestFolder_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a path", &Folder{Path: "a/b"}, true},
		{"no path", &Folder{}, false},
	})
}

func TestFolder_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"a level", &Folder{Path: "a", Level: "embed"}, true},
		{"every attribute on the root", &Folder{Seal: "open", Level: "inherit", Pipeline: "code", Head: "on"}, true},
		{"nothing to change", &Folder{Path: "a"}, false},
		{"an unknown seal", &Folder{Path: "a", Seal: "half"}, false},
		{"an unknown level", &Folder{Path: "a", Level: "deep"}, false},
		{"an unknown pipeline", &Folder{Path: "a", Pipeline: "text"}, false},
		{"an unknown head flag", &Folder{Path: "a", Head: "yes"}, false},
	})
}

func TestFolderFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the zero filter", &FolderFilter{}, true},
		{"a root, own only", &FolderFilter{Root: "a", Own: true}, true},
	})
}
