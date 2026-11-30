package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidate(t *testing.T) {
	t.Run("a valid object passes", func(t *testing.T) {
		assert.NoError(t, Validate(&Line{Path: "a.go", Start: 1, End: 1}, TagUpdate))
	})
	t.Run("an invalid object wraps ErrInvalid", func(t *testing.T) {
		err := Validate(&Line{}, TagUpdate)
		assert.ErrorIs(t, err, ErrInvalid)
		assert.Contains(t, err.Error(), "path")
	})
}

// validCase is one object of a validation test and whether it is valid.
type validCase struct {
	name  string
	obj   any
	valid bool
}

// checkValid runs every case as a subtest validating its object by tag.
func checkValid(t *testing.T, tag string, cases []validCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.obj, tag)
			if c.valid {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrInvalid)
			}
		})
	}
}
