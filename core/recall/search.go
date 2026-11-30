package recall

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/system"
	"github.com/siherrmann/miner/model"
)

// ErrNoCloud is returned by Search when the workspace holds no cloud of the signature and scope asked for.
var ErrNoCloud = errors.New("recall: no cloud of this signature and scope (update recall, create row and create background, then index)")

// Search selects the k atoms (at least 1) of the cloud of sig and scope whose rows lie closest to the question, best first, with the score of
// each: the cloud as the last index run built it. The question's rows have the width of the atoms' rows (see the package doc); fewer than k
// atoms come back when the scope has fewer.
func Search(ctx context.Context, ws *knowledge.Workspace, sig string, scope model.RowFilter, q Question, k int) (hits []Hit, err error) {
	m, ok, err := loadMeta(ctx, ws)
	if err != nil {
		return nil, err
	}
	if !ok || m.Version != version || m.Sig != sig || scopeKey(m.Scope) != scopeKey(scope) {
		return nil, ErrNoCloud
	}
	o, c, err := open(ctx, ws, m)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.close()) }()
	if d, err := width(q.Tokens, q.Rows); err != nil {
		return nil, err
	} else if d != c.d {
		return nil, fmt.Errorf("recall: question rows of width %d, the cloud's have %d: %w", d, c.d, errInvalid)
	}
	qr := c.newQuery(floatRows(q.Rows, c.d))
	qr.preselect()
	qr.similarity()
	qr.questionHubness()
	us := c.unitScores(qr.scores(scoreContrast | scoreCSLS))
	for _, f := range selectUnits(us, min(max(k, 1), len(us))) { // beyond the units the selection holds only -1
		if f >= 0 {
			hits = append(hits, Hit{Atom: o.Atoms[f], Score: us[f]})
		}
	}
	return hits, nil
}

// open pulls the two files of the cloud m into the cache, reads the object and maps U. The caller closes the cloud.
func open(ctx context.Context, ws *knowledge.Workspace, m meta) (*object, *cloud, error) {
	for _, rel := range []string{m.U, m.Object} {
		if ok, err := ws.Cache().Pull(ctx, rel); err != nil {
			return nil, nil, err
		} else if !ok {
			return nil, nil, fmt.Errorf("recall: the store has no %s: %w", rel, ErrNoCloud)
		}
	}
	objPath, err := ws.Cache().Path(m.Object)
	if err != nil {
		return nil, nil, err
	}
	raw, err := os.ReadFile(objPath)
	if err != nil {
		return nil, nil, fmt.Errorf("recall: %w", err)
	}
	o, err := decodeObject(raw)
	if err != nil {
		return nil, nil, err
	}
	uPath, err := ws.Cache().Path(m.U)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(uPath)
	if err != nil {
		return nil, nil, fmt.Errorf("recall: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("recall: %w", err), f.Close())
	}
	if want := int64(o.N) * int64(o.D) * 2; st.Size() != want {
		return nil, nil, errors.Join(fmt.Errorf("recall: %s holds %d bytes, the cloud has %d: %w", m.U, st.Size(), want, errInvalid), f.Close())
	}
	u, err := system.Sys.MmapReadOnly(f, int(st.Size()))
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("recall: %w", err), f.Close())
	}
	c, err := o.cloud(u)
	if err != nil {
		return nil, nil, errors.Join(err, system.Sys.Munmap(u), f.Close())
	}
	c.file = f
	return o, c, nil
}
