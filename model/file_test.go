package model

import "testing"

func TestFile_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a path and content", &File{Path: "a.go", Content: "x"}, true},
		{"an empty file", &File{Path: "a.go"}, true},
		{"no path", &File{Content: "x"}, false},
	})
}

func TestFile_ValidateUpdate(t *testing.T) {
	checkValid(t, TagUpdate, []validCase{
		{"new content", &File{Path: "a.go", Content: "x"}, true},
		{"a seal", &File{Path: "a.go", Seal: "sealed"}, true},
		{"content and a seal", &File{Path: "a.go", Content: "x", Seal: "open"}, false},
		{"an unknown seal", &File{Path: "a.go", Seal: "half"}, false},
		{"no path", &File{Content: "x"}, false},
	})
}

func TestFileFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the zero filter", &FileFilter{}, true},
		{"a folder, recursive, all", &FileFilter{Folder: "a", Recursive: true, All: true}, true},
	})
}
