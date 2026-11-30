package recall

import (
	"context"
	"errors"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// State is what the workspace holds for the cloud of a signature and scope, read without building anything.
type State struct {
	// Atoms are the atoms of the scope, MissingRows those of them without rows of the signature.
	Atoms       int `json:"atoms"`
	MissingRows int `json:"missing_rows"`
	// MissingBackground says the rows of the background question (Background) are not handed in.
	MissingBackground bool `json:"missing_background"`
	// Built says the workspace holds a cloud of this signature and scope; Current that it was built from the rows and the background held
	// now, so the next index run has nothing to build.
	Built   bool `json:"built"`
	Current bool `json:"current"`
}

// status reports the State of the cloud of sig and scope: what is handed in, what is missing and whether the stored cloud is current.
func status(ctx context.Context, ws *knowledge.Workspace, sig string, scope model.RowFilter) (st State, err error) {
	bgHash, err := backgroundHash(ctx, ws, sig)
	if err != nil {
		return st, err
	}
	st.MissingBackground = bgHash == ""
	m, ok, err := loadMeta(ctx, ws)
	if err != nil {
		return st, err
	}
	st.Built = ok && m.Version == version && m.Sig == sig && scopeKey(m.Scope) == scopeKey(scope)
	v, err := feed.OpenRow(ctx, ws, sig, scope)
	var missing *feed.MissingRowsError
	switch {
	case errors.As(err, &missing):
		st.Atoms, st.MissingRows = missing.Total, missing.Missing
		return st, nil
	case errors.Is(err, feed.ErrNoAtoms):
		return st, nil
	case err != nil:
		return st, err
	}
	defer func() { err = errors.Join(err, v.Close()) }()
	st.Atoms = len(v.Atoms)
	st.Current = st.Built && !st.MissingBackground && m.Inputs == inputs(sig, scope, bgHash, v)
	return st, nil
}
