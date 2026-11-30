package ents

import "bytes"

// sniffLen is how much of a file LooksText reads: the same window git uses to call a file binary.
const sniffLen = 8000

// LooksText reports whether data (the head of a file is enough) is text a person wrote: it holds
// no NUL byte. A binary (an image, an archive, a compiled file) has one within its first bytes;
// UTF-8, Latin-1 and Windows text never does. Text is cut into atoms, binary is not.
func LooksText(head []byte) bool {
	if len(head) > sniffLen {
		head = head[:sniffLen]
	}
	return bytes.IndexByte(head, 0) < 0
}
