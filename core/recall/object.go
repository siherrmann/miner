package recall

import (
	"bytes"
	"encoding/gob"
	"fmt"

	"github.com/siherrmann/miner/model"
)

// Bounds of a persisted cloud: wider than any hidden layer and more rows than any project, small enough that the size of U (rows * width * 2)
// cannot overflow and every row index fits an int32.
const (
	maxD    = 1 << 20
	maxRows = 1<<31 - 1
)

// object is the persisted cloud but its rows U (a file of its own, mapped), and the atoms its units are: what Search reads back.
type object struct {
	Version                string
	N, D, K                int
	Mu, Mult, Hub, Bg      []float32
	Shared                 []bool
	Offs, ListOff, ListRow []int32
	CenH                   []uint16
	Atoms                  []model.RowAtom // unit f is Atoms[f]
}

// objectOf is the object of the cloud c of the atoms.
func objectOf(c *cloud, atoms []model.RowAtom) *object {
	return &object{Version: version, N: c.n, D: c.d, K: c.k, Mu: c.mu, Mult: c.mult, Hub: c.hub, Bg: c.bg, Shared: c.shared,
		Offs: c.offs, ListOff: c.listOff, ListRow: c.listRow, CenH: c.cenH, Atoms: atoms}
}

// encode serializes the object.
func (o *object) encode() ([]byte, error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(o); err != nil {
		return nil, fmt.Errorf("recall: encode the cloud: %w", err)
	}
	return b.Bytes(), nil
}

// decodeObject reads an object. It comes from the store, so it is checked before any of its offsets is used: a malformed object is an error,
// never a read outside a table.
func decodeObject(b []byte) (*object, error) {
	var o object
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&o); err != nil {
		return nil, fmt.Errorf("recall: cloud object: %w", err)
	}
	if o.Version != version {
		return nil, fmt.Errorf("recall: cloud version %q, this binary reads %q (run the index again): %w", o.Version, version, errInvalid)
	}
	if err := o.check(); err != nil {
		return nil, err
	}
	return &o, nil
}

// check verifies that every table of o has its size and every offset and row index points inside the table it names.
func (o *object) check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("recall: cloud object: %s: %w", fmt.Sprintf(format, args...), errInvalid)
	}
	offsets := func(name string, off []int32, count, target int) error {
		if len(off) != count+1 || off[0] != 0 || int(off[count]) != target {
			return bad("%s: %d offsets for %d entries of %d rows", name, len(off), count, target)
		}
		for i := 1; i < len(off); i++ {
			if off[i] < off[i-1] {
				return bad("%s: offset %d goes back", name, i)
			}
		}
		return nil
	}
	switch {
	case o.D < 1 || o.D > maxD || o.N < 1 || o.N > maxRows:
		return bad("%d rows of width %d", o.N, o.D)
	case o.K < 1 || o.K > min(o.N, clustersMax):
		return bad("%d clusters of %d rows", o.K, o.N)
	case len(o.Mu) != o.D || len(o.CenH) != o.K*o.D:
		return bad("%d means, %d centroid values for %d clusters of width %d", len(o.Mu), len(o.CenH), o.K, o.D)
	case len(o.Mult) != o.N || len(o.Hub) != o.N || len(o.Bg) != o.N || len(o.Shared) != o.N || len(o.ListRow) != o.N:
		return bad("tables of %d, %d, %d, %d and %d rows for %d", len(o.Mult), len(o.Hub), len(o.Bg), len(o.Shared), len(o.ListRow), o.N)
	case len(o.Atoms) < 1:
		return bad("no units")
	}
	if err := offsets("units", o.Offs, len(o.Atoms), o.N); err != nil {
		return err
	}
	if err := offsets("clusters", o.ListOff, o.K, o.N); err != nil {
		return err
	}
	for i, r := range o.ListRow {
		if r < 0 || int(r) >= o.N {
			return bad("cluster row %d is %d of %d", i, r, o.N)
		}
	}
	return nil
}

// cloud is the cloud of the object with its rows u ([N x D] halves).
func (o *object) cloud(u []byte) (*cloud, error) {
	if int64(len(u)) != int64(o.N)*int64(o.D)*2 {
		return nil, fmt.Errorf("recall: %d bytes of rows for %d rows of width %d: %w", len(u), o.N, o.D, errInvalid)
	}
	return &cloud{n: o.N, d: o.D, k: o.K, u: u, mu: o.Mu, mult: o.Mult, hub: o.Hub, bg: o.Bg, shared: o.Shared,
		offs: o.Offs, listOff: o.ListOff, listRow: o.ListRow, cenH: o.CenH}, nil
}
