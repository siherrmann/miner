package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDiagnostic_String(t *testing.T) {
	tests := []struct {
		name string
		d    Diagnostic
		want string
	}{
		{"with a column it is path:line:column", Diagnostic{Path: "a.go", Line: 3, Column: 7, Message: "boom"}, "a.go:3:7: boom"},
		{"without a column it is path:line", Diagnostic{Path: "a.go", Line: 3, Message: "boom"}, "a.go:3: boom"},
		{"a zero line is printed as it is", Diagnostic{Path: "a.go", Message: "boom"}, "a.go:0: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.d.String())
		})
	}
}
