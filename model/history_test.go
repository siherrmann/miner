package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMarker_ValidateCreate(t *testing.T) {
	checkValid(t, TagCreate, []validCase{
		{"a name", &Marker{Name: "good"}, true},
		{"a name with digits", &Marker{Name: "v2"}, true},
		{"a number is a sequence, not a name", &Marker{Name: "42"}, false},
		{"no name", &Marker{}, false},
	})
}

func TestChangeFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the whole history", &ChangeFilter{}, true},
		{"a file after a point", &ChangeFilter{Path: "a.go", After: 3}, true},
		{"a negative after", &ChangeFilter{After: -1}, false},
	})
}

func TestChange_Diff(t *testing.T) {
	t.Run("update", func(t *testing.T) {
		rec := Change{Path: "a.go", OldContent: "a\nb\n", NewContent: "a\nc\nd\n"}
		add, del, patch := rec.Diff()
		assert.Equal(t, 2, add)
		assert.Equal(t, 1, del)
		assert.Contains(t, patch, "+c")
		assert.Contains(t, patch, "--- a.go")
	})
	t.Run("no change", func(t *testing.T) {
		_, _, patch := Change{Path: "a", OldContent: "x", NewContent: "x"}.Diff()
		assert.Empty(t, patch)
	})
	t.Run("move uses the destination", func(t *testing.T) {
		_, _, patch := Change{Path: "a", DestPath: "b", OldContent: "x\n", NewContent: "y\n"}.Diff()
		assert.Contains(t, patch, "+++ b")
	})
}
