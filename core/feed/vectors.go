package feed

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"

	"github.com/siherrmann/miner/core/atomread"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// ErrSigChanged is returned (wrapped) when vectors of another signature or dimension than the stored ones are handed in or asked for: the embedder changed. DeleteVector drops the
// stored vectors; every atom is then pending again.
var ErrSigChanged = errors.New("the embedder changed (feed.DeleteVector drops the stored vectors, then every atom is pending again)")

// metaVec is the meta key that holds the model.VectorInfo of the stored vectors.
const metaVec = "feed/vec"

// GetVector returns what the workspace holds (ok == false: nothing was ever stored).
func GetVector(ctx context.Context, ws *knowledge.Workspace) (info model.VectorInfo, ok bool, err error) {
	err = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		info, ok, err = readVecInfo(tx, ws.RootID)
		return err
	})
	return info, ok, err
}

// readVecInfo reads the model.VectorInfo of the scope (ok == false: nothing was ever stored).
func readVecInfo(tx *catalog.Tx, root string) (model.VectorInfo, bool, error) {
	var info model.VectorInfo
	raw, err := catalog.GetMeta(tx, root, metaVec)
	if err != nil || raw == "" {
		return info, false, err
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return info, false, fmt.Errorf("feed: vector info: %w", err)
	}
	return info, true, nil
}

// checkVecSig refuses vectors of signature sig and dimension dim (0: any) when the stored ones (info, ok) are of another.
func checkVecSig(info model.VectorInfo, ok bool, sig string, dim int) error {
	switch {
	case !ok:
		return nil
	case info.Sig != sig:
		return fmt.Errorf("feed: the vectors were made by %q, these are by %q: %w", info.Sig, sig, ErrSigChanged)
	case dim > 0 && info.Dim != dim:
		return fmt.Errorf("feed: the vectors have %d values, these have %d: %w", info.Dim, dim, ErrSigChanged)
	}
	return nil
}

// ListVector lists the atoms of the folders at level embed that have no vector yet, with their text -- what the embedder has to compute, nothing else. o.Sig is the signature
// of the embedder that will do it: when the workspace holds vectors of another signature the call fails with ErrSigChanged (DeleteVector, then every atom is pending).
func ListVector(ctx context.Context, ws *knowledge.Workspace, o model.VectorFilter) ([]model.Atom, error) {
	sig := o.Sig
	info, ok, err := GetVector(ctx, ws)
	if err != nil {
		return nil, err
	}
	if err := checkVecSig(info, ok, sig, 0); err != nil {
		return nil, err
	}
	levels, err := ws.Levels(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	docs, _, err := atomread.Docs(ctx, ws, func(e catalog.Entry) bool {
		if seen[e.Blob] || levels.Of(e.Path) != catalog.LevelEmbed {
			return false
		}
		seen[e.Blob] = true
		return true
	})
	if err != nil {
		return nil, err
	}
	// the hashes without a row, found in one read transaction
	missing := map[string]bool{}
	err = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		for _, d := range docs {
			for _, a := range d.Atoms {
				if _, done := missing[a.Hash]; done {
					continue
				}
				_, gerr := tx.GetRow(ws.RootID, catalog.TableVec, a.Hash)
				if gerr != nil && !errors.Is(gerr, catalog.ErrNotFound) {
					return fmt.Errorf("feed: vector of atom %s: %w", a.Hash, gerr)
				}
				missing[a.Hash] = gerr != nil
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return refsOf(ctx, ws, docs, o.Dir, func(h string) bool { return missing[h] }, "", o.Limit)
}

// VectorBatch is a set of vectors to store: Vecs[i] belongs to the atom Hashes[i].
type VectorBatch struct {
	// Sig is the signature of the embedder, Dim the length of every vector (0: taken from the vectors).
	Sig    string
	Dim    int
	Hashes []string
	Vecs   [][]float32
}

// CreateVector stores the vectors (as fp16, little endian). The first call names the signature and the dimension of the workspace; later calls must match them, else the call
// fails with ErrSigChanged and nothing is stored. Putting a vector for a hash that has one replaces it. It returns how many vectors were stored.
func CreateVector(ctx context.Context, ws *knowledge.Workspace, b VectorBatch) (int, error) {
	if len(b.Hashes) != len(b.Vecs) {
		return 0, fmt.Errorf("feed: %d hashes for %d vectors", len(b.Hashes), len(b.Vecs))
	}
	if b.Sig == "" {
		return 0, fmt.Errorf("feed: the vectors need the signature of their embedder")
	}
	dim := b.Dim
	for i, v := range b.Vecs {
		if dim == 0 {
			dim = len(v)
		}
		if len(v) != dim {
			return 0, fmt.Errorf("feed: vector %d (%s) has %d values, expected %d", i, b.Hashes[i], len(v), dim)
		}
	}
	if dim == 0 {
		return 0, nil
	}
	err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		info, ok, err := readVecInfo(tx, ws.RootID)
		if err != nil {
			return err
		}
		if err := checkVecSig(info, ok, b.Sig, dim); err != nil {
			return err
		}
		info.Sig, info.Dim = b.Sig, dim
		for i, v := range b.Vecs {
			row := make([]byte, 2*dim)
			for j, x := range v {
				binary.LittleEndian.PutUint16(row[2*j:], HalfFromFloat32(x))
			}
			old, gerr := tx.GetRow(ws.RootID, catalog.TableVec, b.Hashes[i])
			switch {
			case gerr == nil:
				info.Sum -= rowSum(b.Hashes[i], old)
			case !errors.Is(gerr, catalog.ErrNotFound):
				return fmt.Errorf("feed: vector of atom %s: %w", b.Hashes[i], gerr)
			}
			if err := tx.PutRow(ws.RootID, catalog.TableVec, b.Hashes[i], row); err != nil {
				return err
			}
			info.Sum += rowSum(b.Hashes[i], row)
		}
		return writeVecInfo(tx, ws.RootID, info)
	})
	if err != nil {
		return 0, err
	}
	return len(b.Hashes), nil
}

// ReadVectors fills dst (len(hashes)*Dim*2 bytes, fp16 little endian) with the stored vector of every hash; have[i] tells whether hashes[i] has one (its row of dst is left as
// it was when it has none).
func ReadVectors(ctx context.Context, ws *knowledge.Workspace, hashes []string, dst []byte) (have []bool, err error) {
	info, ok, err := GetVector(ctx, ws)
	if err != nil || !ok {
		return make([]bool, len(hashes)), err
	}
	row := 2 * info.Dim
	if len(dst) < len(hashes)*row {
		return nil, fmt.Errorf("feed: %d bytes for %d vectors of %d values", len(dst), len(hashes), info.Dim)
	}
	have = make([]bool, len(hashes))
	const slice = 4096
	for s := 0; s < len(hashes); s += slice {
		e := min(s+slice, len(hashes))
		err = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			for i := s; i < e; i++ {
				raw, gerr := tx.GetRow(ws.RootID, catalog.TableVec, hashes[i])
				if errors.Is(gerr, catalog.ErrNotFound) {
					continue
				}
				if gerr != nil {
					return fmt.Errorf("feed: vector of atom %s: %w", hashes[i], gerr)
				}
				if len(raw) != row {
					continue // a row of another width is no vector of this embedder
				}
				copy(dst[i*row:], raw)
				have[i] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return have, nil
}

// DeleteVector drops the stored vectors whose hash is not in keep (atoms that left the catalog) and returns how many went. A nil keep drops every
// vector and the signature: the next CreateVector names a new one.
func DeleteVector(ctx context.Context, ws *knowledge.Workspace, keep map[string]bool) (int, error) {
	if keep == nil {
		return resetVectors(ctx, ws)
	}
	n := 0
	err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		var drop []string
		after := ""
		for {
			rows, err := tx.ScanRows(ws.RootID, catalog.TableVec, catalog.RowFilter{After: after, Limit: 4096})
			if err != nil {
				return err
			}
			for _, r := range rows {
				if !keep[r.Key] {
					drop = append(drop, r.Key)
				}
			}
			if len(rows) < 4096 {
				break
			}
			after = rows[len(rows)-1].Key
		}
		info, ok, err := readVecInfo(tx, ws.RootID)
		if err != nil {
			return err
		}
		for _, k := range drop {
			old, gerr := tx.GetRow(ws.RootID, catalog.TableVec, k)
			if gerr != nil {
				return fmt.Errorf("feed: vector of atom %s: %w", k, gerr)
			}
			info.Sum -= rowSum(k, old)
			if err := tx.DeleteRow(ws.RootID, catalog.TableVec, k); err != nil {
				return err
			}
		}
		n = len(drop)
		if ok && n > 0 {
			return writeVecInfo(tx, ws.RootID, info)
		}
		return nil
	})
	return n, err
}

// resetVectors drops every stored vector and the signature and returns how many vectors went.
func resetVectors(ctx context.Context, ws *knowledge.Workspace) (int, error) {
	n := 0
	err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		var err error
		if n, err = tx.DeleteRows(ws.RootID, catalog.TableVec, ""); err != nil {
			return err
		}
		return tx.DeleteRow(ws.RootID, catalog.TableMeta, metaVec)
	})
	return n, err
}

// writeVecInfo stores the model.VectorInfo of the scope.
func writeVecInfo(tx *catalog.Tx, root string, info model.VectorInfo) error {
	raw, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("feed: vector info: %w", err)
	}
	return catalog.PutMeta(tx, root, metaVec, string(raw))
}

// rowSum is the share of one stored vector in model.VectorInfo.Sum.
func rowSum(hash string, row []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(hash)) // a hash.Hash never returns an error from Write (package hash)
	_, _ = h.Write(row)
	return h.Sum64()
}

// HalfFromFloat32 converts to IEEE binary16 with round-to-nearest-even (values beyond the half range saturate to infinity; NaN stays NaN).
func HalfFromFloat32(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b>>16) & 0x8000
	exp := int32(b>>23) & 0xff
	mant := b & 0x7fffff
	if exp == 0xff {
		if mant != 0 {
			return sign | 0x7e00
		}
		return sign | 0x7c00
	}
	e := exp - 127 + 15
	if e >= 0x1f {
		return sign | 0x7c00
	}
	if e <= 0 {
		if e < -10 {
			return sign
		}
		mant |= 0x800000
		shift := uint(14 - e)
		half := uint32(1) << (shift - 1)
		m := mant >> shift
		rem := mant & ((1 << shift) - 1)
		if rem > half || (rem == half && m&1 == 1) {
			m++
		}
		return sign | uint16(m) // #nosec G115 -- a 24-bit mantissa shifted right by at least 14 and rounded up once: m <= 0x400
	}
	m := mant >> 13
	rem := mant & 0x1fff
	h := uint32(e)<<10 | m
	if rem > 0x1000 || (rem == 0x1000 && h&1 == 1) {
		h++ // may carry into the exponent, which is the correct rounding
	}
	return sign | uint16(h) // #nosec G115 -- e < 0x1f, so h <= 0x7bff before rounding and <= 0x7c00 after
}

// HalfToFloat32 converts from IEEE binary16.
func HalfToFloat32(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp := uint32(h>>10) & 0x1f
	mant := uint32(h & 0x3ff)
	switch exp {
	case 0:
		if mant == 0 {
			return math.Float32frombits(sign)
		}
		e := uint32(127 - 15 + 1)
		for mant&0x400 == 0 {
			mant <<= 1
			e--
		}
		mant &= 0x3ff
		return math.Float32frombits(sign | e<<23 | mant<<13)
	case 0x1f:
		return math.Float32frombits(sign | 0x7f800000 | mant<<13)
	}
	return math.Float32frombits(sign | (exp+127-15)<<23 | mant<<13)
}
