package recall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// filesDir is the folder of the cloud files inside the workspace folder (and so inside its cache folder).
const filesDir = "recall"

// meta is the facet that names the built cloud: what it was built from and its two files (paths relative to the workspace folder): the
// object and the rows U.
type meta struct {
	Version string          `json:"v"`
	Sig     string          `json:"sig"`
	Scope   model.RowFilter `json:"scope"`
	Inputs  string          `json:"in"`
	Object  string          `json:"obj"`
	U       string          `json:"u"`
}

// Report is what Build did.
type Report struct {
	// Built says the cloud was built; Current that it was already built from these inputs (nothing done).
	Built, Current bool
	// Rows, Units, Width and Clusters are the size of the cloud; Bytes what its files hold.
	Rows, Units, Width, Clusters int
	Bytes                        int64
	// The time of every step: centring (two reads of the rows, U written), identical rows, hubness, the background question, e-means, writing
	// the object and pushing both files to the store; Total is the whole Build.
	CenterDur, MultiplicityDur, HubnessDur, BackgroundDur, ClustersDur, PersistDur, TotalDur time.Duration
}

// loadMeta reads the facet of the built cloud (ok false: there is none).
func loadMeta(ctx context.Context, ws *knowledge.Workspace) (meta, bool, error) {
	var m meta
	var raw string
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		raw, err = catalog.GetMeta(tx, ws.RootID, metaCloud)
		return err
	}); err != nil || raw == "" {
		return m, false, err
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return m, false, fmt.Errorf("recall: the facet of the cloud: %w", err)
	}
	return m, true, nil
}

// inputs identifies everything a cloud is built from: the algorithm, the signature, the scope, the background rows and every atom of the
// scope with its rows (an atom's rows are fixed by its hash and head) and its place (what a hit reports).
func inputs(sig string, scope model.RowFilter, bgHash string, v *feed.RowView) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%d\n", version, sig, scopeKey(scope), bgHash, v.N, v.D)
	for i, a := range v.Atoms {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%s\x00%t\x00%d\n", a.Hash, a.Head, a.Path, a.Line, a.Heading, a.Test, v.Offs[i+1]-v.Offs[i])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Build builds the cloud of the rows of sig over the atoms of scope and the background rows of sig, and stores it in the workspace: the rows
// U as a file the cache maps, the rest as an object, both pushed to the store. A cloud built from the same inputs is kept (Report.Current).
// The workspace holds one cloud: a new one replaces the one before. Atoms without rows are a *feed.MissingRowsError, missing background rows
// ErrNoBackground.
func Build(ctx context.Context, ws *knowledge.Workspace, sig string, scope model.RowFilter) (Report, error) {
	t0 := time.Now()
	var rep Report
	bg, bd, bgHash, err := background(ctx, ws, sig)
	if err != nil {
		return rep, err
	}
	v, err := feed.OpenRow(ctx, ws, sig, scope)
	if err != nil {
		return rep, err
	}
	defer v.Close() // read only: closing loses nothing
	switch {
	case v.D != bd:
		return rep, fmt.Errorf("recall: background rows of width %d, the atoms' rows have %d: %w", bd, v.D, errInvalid)
	case v.N > maxRows || v.D > maxD:
		return rep, fmt.Errorf("recall: %d rows of width %d: %w", v.N, v.D, errInvalid)
	}
	rep.Rows, rep.Units, rep.Width = v.N, len(v.Atoms), v.D
	in := inputs(sig, scope, bgHash, v)
	old, haveOld, err := loadMeta(ctx, ws)
	if err != nil {
		return rep, err
	}
	if haveOld && old.Inputs == in {
		rep.Current = true
		return rep, nil
	}
	m := meta{Version: version, Sig: sig, Scope: scope, Inputs: in, Object: filesDir + "/" + in + ".cloud", U: filesDir + "/" + in + ".u"}
	offs := make([]int32, len(v.Offs))
	for i, o := range v.Offs {
		if offs[i], err = rowOffset(o); err != nil {
			return rep, err
		}
	}
	// The rows are what a model read out of the project's texts: the cache keeps U readable by the user only.
	createU := func() (*os.File, error) { return ws.Cache().Create(m.U) }
	c, st, err := buildCloud(ctx, v.D, offs, v.CopyRange, bg, createU)
	if err != nil {
		return rep, err
	}
	defer c.close() // the mapping of a file that is written and pushed: closing loses nothing
	rep.Clusters = c.k
	rep.CenterDur, rep.MultiplicityDur, rep.HubnessDur, rep.BackgroundDur, rep.ClustersDur = st.center, st.multiplicity, st.hubness, st.background, st.clusters
	tp := time.Now()
	if rep.Bytes, err = persist(ctx, ws, m, objectOf(c, v.Atoms), int64(len(c.u))); err != nil {
		return rep, err
	}
	if haveOld && old.Object != m.Object {
		// what is left of a cloud that could not be removed (a reader on Windows still maps it) only takes space: the facet no longer names it
		_ = errors.Join(ws.Cache().Remove(ctx, old.U), ws.Cache().Remove(ctx, old.Object))
	}
	rep.PersistDur, rep.TotalDur = time.Since(tp), time.Since(t0)
	rep.Built = true
	return rep, nil
}

// persist writes the object next to U in the cache, pushes both to the store (U first: a facet never names files the store does not hold) and
// stores the facet. It returns the bytes of both files.
func persist(ctx context.Context, ws *knowledge.Workspace, m meta, o *object, uBytes int64) (int64, error) {
	raw, err := o.encode()
	if err != nil {
		return 0, err
	}
	f, err := ws.Cache().Create(m.Object)
	if err != nil {
		return 0, err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		return 0, fmt.Errorf("recall: write the cloud: %w", err)
	}
	if err := ws.Cache().Push(ctx, m.U); err != nil {
		return 0, err
	}
	if err := ws.Cache().Push(ctx, m.Object); err != nil {
		return 0, err
	}
	val, err := json.Marshal(m)
	if err != nil {
		return 0, fmt.Errorf("recall: %w", err)
	}
	if err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, metaCloud, string(val)) }); err != nil {
		return 0, err
	}
	return uBytes + int64(len(raw)), nil
}

// rowOffset converts a unit offset of the rows to the int32 the cloud keeps, so
// a project with more than maxRows rows fails with an error instead of wrapping.
func rowOffset(o int) (int32, error) {
	if o < 0 || o > maxRows {
		return 0, fmt.Errorf("recall: row offset %d beyond the %d rows a cloud holds: %w", o, maxRows, errInvalid)
	}
	return int32(o), nil
}
