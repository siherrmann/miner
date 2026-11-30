package ents

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLooksText(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{"plain text is text", []byte("plain text\nwith lines"), true},
		{"a legacy encoding is still text", []byte("Gr\xfc\xdfe aus Windows-1252"), true},
		{"nothing is text", nil, true},
		{"a NUL byte is a binary", []byte("GIF89a\x00\x01"), false},
		{"only the head is looked at", []byte(strings.Repeat("a", 9000) + "\x00"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, LooksText(c.data))
		})
	}
}
