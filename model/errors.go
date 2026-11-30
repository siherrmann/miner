package model

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalid is wrapped by every error of Validate: the input of a method of
// the API breaks the validation tags of its model object.
var ErrInvalid = errors.New("invalid input")

// ErrNotFound is wrapped by the errors of the API that name an object that is
// not there.
var ErrNotFound = errors.New("not found")

// ErrExists is wrapped by the errors of a Create of the API whose object is
// there already.
var ErrExists = errors.New("exists already")

// AmbiguousError is the error of a lookup by a bare name that more than one
// declaration has. Locations are the refs that name each of them, exactly as
// the lookup takes them (path:Name, path:Type.method where one file holds
// several), so a caller retries with one of them instead of guessing.
type AmbiguousError struct {
	Name      string   `json:"name"`
	Locations []string `json:"locations"`
}

// Error names the declarations of the name and how to pick one.
func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%q is ambiguous: %d declarations have this name -- give one of %s",
		e.Name, len(e.Locations), strings.Join(e.Locations, ", "))
}
