package model

import (
	"testing"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/stretchr/testify/assert"
)

func TestGraphFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the folders of the root", &GraphFilter{Level: "dir"}, true},
		{"the symbols of a file", &GraphFilter{Root: "a.go", Level: "symbol"}, true},
		{"no level", &GraphFilter{Root: "a"}, false},
		{"an unknown level", &GraphFilter{Level: "module"}, false},
	})
}

func TestTreeFilter_ValidateList(t *testing.T) {
	checkValid(t, TagList, []validCase{
		{"the whole tree", &TreeFilter{Depth: -1, Symbols: true}, true},
		{"the zero filter", &TreeFilter{}, true},
	})
}

func TestNodeName(t *testing.T) {
	t.Run("the name attribute, empty when absent", func(t *testing.T) {
		assert.Equal(t, "app", NodeName(gwmodel.Node{ID: "cmd/app", Attributes: map[string]string{AttrName: "app", AttrKind: "file", AttrWeight: "1"}}))
		assert.Empty(t, NodeName(gwmodel.Node{}))
	})
}

func TestNodeKind(t *testing.T) {
	t.Run("the kind attribute, empty when absent", func(t *testing.T) {
		assert.Equal(t, "file", NodeKind(gwmodel.Node{ID: "cmd/app", Attributes: map[string]string{AttrName: "app", AttrKind: "file", AttrWeight: "1"}}))
		assert.Empty(t, NodeKind(gwmodel.Node{}))
	})
}

func TestNodeWeight(t *testing.T) {
	t.Run("the weight attribute, zero when absent or unparsable", func(t *testing.T) {
		assert.Equal(t, 42, NodeWeight(gwmodel.Node{ID: "x", Attributes: map[string]string{AttrName: "x", AttrKind: "dir", AttrWeight: "42"}}))
		assert.Zero(t, NodeWeight(gwmodel.Node{}), "absent attribute")
		assert.Zero(t, NodeWeight(gwmodel.Node{Attributes: map[string]string{AttrWeight: "heavy"}}), "unparsable weight")
	})
}

func TestNodeExternal(t *testing.T) {
	t.Run("only the literal true marks a node external", func(t *testing.T) {
		assert.True(t, NodeExternal(gwmodel.Node{ID: "x", Attributes: map[string]string{AttrName: "x", AttrKind: "dir", AttrWeight: "0", AttrExternal: "true"}}))
		assert.False(t, NodeExternal(gwmodel.Node{ID: "x", Attributes: map[string]string{AttrName: "x", AttrKind: "dir", AttrWeight: "0"}}))
		assert.False(t, NodeExternal(gwmodel.Node{}))
		assert.False(t, NodeExternal(gwmodel.Node{Attributes: map[string]string{AttrExternal: "yes"}}), "only the literal true counts")
	})
}

func TestEdgeWeight(t *testing.T) {
	t.Run("the weight attribute, zero when absent or unparsable", func(t *testing.T) {
		assert.Equal(t, 5, EdgeWeight(gwmodel.Edge{From: "a", To: "b", Attributes: map[string]string{AttrWeight: "5"}}))
		assert.Zero(t, EdgeWeight(gwmodel.Edge{}))
		assert.Zero(t, EdgeWeight(gwmodel.Edge{Attributes: map[string]string{AttrWeight: "-"}}))
	})
}

func TestEdgeApproximate(t *testing.T) {
	t.Run("only an edge marked approximate is", func(t *testing.T) {
		assert.True(t, EdgeApproximate(gwmodel.Edge{From: "a", To: "b", Attributes: map[string]string{AttrWeight: "1", AttrApproximate: "true"}}))
		assert.False(t, EdgeApproximate(gwmodel.Edge{From: "a", To: "b", Attributes: map[string]string{AttrWeight: "1"}}))
		assert.False(t, EdgeApproximate(gwmodel.Edge{}))
	})
}

func TestEdgeInterface(t *testing.T) {
	t.Run("the interface an edge goes through, empty without one", func(t *testing.T) {
		assert.Equal(t, "Closer", EdgeInterface(gwmodel.Edge{From: "a", To: "b", Attributes: map[string]string{AttrWeight: "1", AttrApproximate: "true", AttrInterface: "Closer"}}))
		assert.Empty(t, EdgeInterface(gwmodel.Edge{From: "a", To: "b", Attributes: map[string]string{AttrWeight: "1", AttrApproximate: "true"}}))
		assert.Empty(t, EdgeInterface(gwmodel.Edge{}))
	})
}
