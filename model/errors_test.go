package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAmbiguousError_Error(t *testing.T) {
	t.Run("names every ref to retry with", func(t *testing.T) {
		err := &AmbiguousError{Name: "Get", Locations: []string{"a.go:Mem.Get", "a.go:Half.Get"}}
		assert.Equal(t, `"Get" is ambiguous: 2 declarations have this name -- give one of a.go:Mem.Get, a.go:Half.Get`, err.Error())
	})
}
