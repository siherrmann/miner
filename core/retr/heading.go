package retr

import (
	"context"

	"github.com/siherrmann/miner/core/atomread"
)

// Heading returns the nearest heading line above chunk c (without the leading
// '#' marks), for example "Ordentliche Kündigung des Vermieters": the
// place a reader needs to name a passage that does not carry its own heading.
// It is empty for a chunk without a heading above it (source code).
func (x *Index) Heading(ctx context.Context, c int) (string, error) {
	ch := x.D.Chunks[c]
	data, err := x.blobBytes(ctx, ch.Blob)
	if err != nil {
		return "", err
	}
	return atomread.HeadingAt(string(data), int(ch.Start)), nil
}
