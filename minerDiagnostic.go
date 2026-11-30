package miner

import (
	"context"

	"github.com/siherrmann/miner/model"
)

// ListDiagnostic returns the problems the grammar found in the files the
// mutations of this Miner wrote since the last call, in file and position
// order, and forgets them. A mutation writes what it is given; these say
// that what it wrote does not parse cleanly.
func (m *Miner) ListDiagnostic(ctx context.Context) ([]model.Diagnostic, error) {
	return m.db.ListDiagnostic(), nil
}
