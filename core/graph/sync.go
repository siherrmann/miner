package graph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// algoVersion identifies how counters and pairs are derived from mention sets;
// a change recounts everything.
const algoVersion = "graph-v1"

// Meta keys of the scope (TableMeta).
const (
	metaState      = "graph"
	metaVerPfx     = "v/" // v/<blob hash>: the pipeline version of that blob's mention set (its stage is part of it)
	metaContribPfx = "c/" // c/<blob hash>: this blob's mention set is counted
)

// State is the scope facet that points at the derived graph.
type State struct {
	AliasSig   string `json:"as"`
	Algo       string `json:"al"`
	Windows    int64  `json:"w"`             // windows counted (N of the PMI)
	Blobs      int    `json:"b"`             // blobs counted
	Entities   int    `json:"e"`             // entity rows
	SegSeq     uint64 `json:"ss"`            // sequence number of the current segment
	Seg        string `json:"seg,omitempty"` // object (blob store hash) holding the co-occurrence segment
	Nodes      int    `json:"n"`
	Edges      int    `json:"ed"`
	PartSeg    uint64 `json:"ps"`             // segment sequence the partition was computed on (0 = none)
	Part       string `json:"part,omitempty"` // object holding the partition
	PartSegObj string `json:"pso,omitempty"`  // object of the segment the partition was computed on (the warm start needs it)
	Fine       int    `json:"nf"`
	Coarse     int    `json:"nc"`
}

// loadState reads the state facet (zero State if none).
func loadState(ctx context.Context, ws *knowledge.Workspace) (State, error) {
	var st State
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		v, err := catalog.GetMeta(tx, ws.RootID, metaState)
		if err != nil || v == "" {
			return err
		}
		return json.Unmarshal([]byte(v), &st)
	})
	return st, err
}

// putState stores the state facet of root.
func putState(tx *catalog.Tx, root string, st State) error {
	raw, _ := json.Marshal(st)
	return catalog.PutMeta(tx, root, metaState, string(raw))
}

// aliasSig identifies an alias table: a change of it recounts everything.
func aliasSig(al map[string]string) string {
	keys := make([]string, 0, len(al))
	for k := range al {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(al[k]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// SyncReport describes one Sync.
type SyncReport struct {
	Full       bool
	Reason     string
	Added      int // blobs whose contribution was added
	Retracted  int // blobs whose contribution was subtracted
	Live       int // blobs counted afterwards
	Entities   int
	Windows    int64
	Nodes      int
	Edges      int
	EntTouched int
	Touched    map[string]bool // entity keys whose counters or pairs changed
	OldSeg     string          // previous segment object (still stored), "" if none
	OldPart    string
	SegBytes   int64
	ReadDur    time.Duration // reading mention sets
	ContribDur time.Duration // folding them into contributions
	CatalogDur time.Duration // entity rows, contribution rows
	SegmentDur time.Duration // merging pairs and writing the segment
	TotalDur   time.Duration
	SegSeq     uint64
}

// applyEnt adds the signed change acc to the entity row (a zero row is created
// as key) and derives its type and origin again.
func applyEnt(row *catalog.Entity, key string, acc *entAcc) {
	if row.Key == "" {
		row.Key, row.Name = key, acc.Name
	}
	row.Atoms += acc.Atoms
	row.Blobs += acc.Blobs
	row.Score += acc.Score
	row.Grammar += acc.Grammar
	if row.Types == nil {
		row.Types = map[string]int{}
	}
	for t, n := range acc.Types {
		row.Types[t] += n
		if row.Types[t] <= 0 {
			delete(row.Types, t)
		}
	}
	if len(row.Types) == 0 {
		row.Types = nil
	}
	row.Typ = ""
	best := 0
	for t, n := range row.Types {
		if n > best || (n == best && t < row.Typ) {
			row.Typ, best = t, n
		}
	}
	row.Origin = catalog.OriginModel
	if row.Grammar > 0 {
		row.Origin = catalog.OriginGrammar
	}
}

// intern numbers the entity keys of one Sync.
type intern struct {
	id    map[string]uint32
	names []string
}

// of returns the number of s, giving it the next one when it is new.
func (in *intern) of(s string) (uint32, error) {
	if i, ok := in.id[s]; ok {
		return i, nil
	}
	i, err := toU32(int64(len(in.names)), "entity keys")
	if err != nil {
		return 0, err
	}
	in.id[s] = i
	in.names = append(in.names, s)
	return i, nil
}

// toU32 converts a count or an index to the uint32 a segment stores, so a
// project that outgrows it fails with an error instead of wrapping.
func toU32(v int64, what string) (uint32, error) {
	if v < 0 || v > math.MaxUint32 {
		return 0, fmt.Errorf("graph: %s %d does not fit in 32 bits: %w", what, v, model.ErrInvalid)
	}
	return uint32(v), nil
}

// edgeVal is the windows and blobs of one pair.
type edgeVal struct{ c, nb int64 }

// pairKey is the key of the undirected pair a, b.
func pairKey(a, b uint32) uint64 {
	if a > b {
		a, b = b, a
	}
	return uint64(a)<<32 | uint64(b)
}

// unpair returns the two ends of a pair key, the smaller one first.
func unpair(k uint64) (a, b uint32) {
	return uint32(k >> 32), uint32(k) // #nosec G115 -- pairKey built k from two uint32: the high and the low half are each one of them
}

// syncCounts brings the entity counters, the pair counts and the co-occurrence
// segment up to date with the live mention sets. The work is keyed by blob hash:
// a blob whose mention set is not counted yet is added, a counted blob that no
// entry points at any more is retracted (its contribution is computed again from
// its stored set and subtracted), everything else is untouched. A change of the
// alias table, of the pipeline version or of the algorithm recounts from
// scratch. All catalog changes happen in one transaction.
func syncCounts(ctx context.Context, ws *knowledge.Workspace, p Params) (SyncReport, error) {
	t0 := time.Now()
	rep := SyncReport{Touched: map[string]bool{}}
	root := ws.RootID
	var (
		state       State
		haveState   bool
		aliases     map[string]string
		live        = map[string]bool{}
		sets        []string
		contributed = map[string]string{} // blob -> version of the set that was counted
		vers        = map[string]string{} // blob -> version of its set now
	)
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		v, err := catalog.GetMeta(tx, root, metaState)
		if err != nil {
			return err
		}
		if v != "" {
			haveState = true
			if err := json.Unmarshal([]byte(v), &state); err != nil {
				return err
			}
		}
		if aliases, err = catalog.ScanAliases(tx, root); err != nil {
			return err
		}
		bs, err := tx.ScanBlobs(root, catalog.BlobFilter{})
		if err != nil {
			return err
		}
		for _, b := range bs {
			if b.Refs > 0 {
				live[b.Hash] = true
			}
		}
		vrows, err := tx.ScanRows(root, catalog.TableMeta, catalog.RowFilter{Prefix: metaVerPfx})
		if err != nil {
			return err
		}
		for _, r := range vrows {
			h := strings.TrimPrefix(r.Key, metaVerPfx)
			sets = append(sets, h)
			vers[h] = string(r.Val)
		}
		rows, err := tx.ScanRows(root, catalog.TableMeta, catalog.RowFilter{Prefix: metaContribPfx})
		if err != nil {
			return err
		}
		for _, r := range rows {
			contributed[strings.TrimPrefix(r.Key, metaContribPfx)] = string(r.Val)
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	al := ents.Aliases(aliases)
	sig := aliasSig(aliases)
	var liveSets []string
	hasSet := map[string]bool{}
	for _, h := range sets {
		hasSet[h] = true
		if live[h] {
			liveSets = append(liveSets, h)
		}
	}
	liveSet := map[string]bool{}
	for _, h := range liveSets {
		liveSet[h] = true
	}
	var dead, add []string
	var changed bool
	for h := range contributed {
		if !liveSet[h] {
			dead = append(dead, h)
		}
	}
	for _, h := range liveSets {
		c, counted := contributed[h]
		if !counted {
			add = append(add, h)
		} else if c != vers[h] {
			changed = true // the set of a counted blob was replaced (stage or pipeline version): its old contribution is gone
		}
	}
	sort.Strings(dead)
	sort.Strings(add)

	switch {
	case !haveState:
		rep.Full, rep.Reason = true, "no graph yet"
	case changed:
		rep.Full, rep.Reason = true, "density level or pipeline version of a blob changed"
	case state.AliasSig != sig:
		rep.Full, rep.Reason = true, "alias table changed"
	case state.Algo != algoVersion+fmt.Sprint(p.MaxWindowKeys):
		rep.Full, rep.Reason = true, "algorithm or parameters changed"
	}
	for _, h := range dead {
		if !hasSet[h] {
			rep.Full, rep.Reason = true, "a counted blob lost its mention set"
		}
	}
	if !rep.Full && len(dead) == 0 && len(add) == 0 && state.SegSeq != 0 {
		rep.Live, rep.Entities, rep.Windows, rep.Nodes, rep.Edges = state.Blobs, state.Entities, state.Windows, state.Nodes, state.Edges
		rep.TotalDur = time.Since(t0)
		rep.SegSeq = state.SegSeq
		return rep, nil
	}

	// --- contributions
	// reading in one snapshot per chunk keeps the number of transactions low
	readAll := func(hs []string) (map[string]catalog.MentionSet, error) {
		out := make(map[string]catalog.MentionSet, len(hs))
		for start := 0; start < len(hs); start += 256 {
			end := min(start+256, len(hs))
			err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
				for _, h := range hs[start:end] {
					ms, err := catalog.GetMentions(tx, root, h)
					if err != nil {
						return fmt.Errorf("graph: mention set %s: %w", h, err)
					}
					out[h] = ms
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	tr := time.Now()
	var retractSets, addSets map[string]catalog.MentionSet
	if rep.Full {
		if addSets, err = readAll(liveSets); err != nil {
			return rep, err
		}
		add, dead = liveSets, nil
	} else {
		if retractSets, err = readAll(dead); err != nil {
			return rep, err
		}
		if addSets, err = readAll(add); err != nil {
			return rep, err
		}
	}
	rep.ReadDur = time.Since(tr)

	tc := time.Now()
	type signed struct {
		c    *contribution
		sign int
	}
	var contribs []signed
	for _, h := range dead {
		contribs = append(contribs, signed{contribute(retractSets[h], al, p.MaxWindowKeys), -1})
	}
	for _, h := range add {
		contribs = append(contribs, signed{contribute(addSets[h], al, p.MaxWindowKeys), +1})
	}
	// fold all contributions into signed per-entity and per-pair sums
	entSum := map[string]*entAcc{}
	pairSum := map[[2]string]edgeVal{}
	var winDelta int64
	for _, sc := range contribs {
		winDelta += int64(sc.sign * sc.c.Windows)
		for k, a := range sc.c.Ents {
			s := entSum[k]
			if s == nil {
				s = &entAcc{Types: map[string]int{}}
				entSum[k] = s
			}
			if sc.sign > 0 && s.Name == "" {
				s.Name = a.Name
			}
			s.Atoms += sc.sign * a.Atoms
			s.Blobs += sc.sign * a.Blobs
			s.Score += float64(sc.sign) * a.Score
			s.Grammar += sc.sign * a.Grammar
			for t, n := range a.Types {
				s.Types[t] += sc.sign * n
			}
		}
		for pk, pa := range sc.c.Pairs {
			e := pairSum[pk]
			e.c += int64(sc.sign * pa.Windows)
			e.nb += int64(sc.sign * pa.Blobs)
			pairSum[pk] = e
		}
	}
	rep.ContribDur = time.Since(tc)
	rep.Added, rep.Retracted = len(add), len(dead)

	// --- old segment, merged with the pair deltas
	ts := time.Now()
	in := &intern{id: map[string]uint32{}}
	edges := map[uint64]edgeVal{}
	if !rep.Full && state.Seg != "" {
		rep.OldSeg = state.Seg
		oldSeg, gerr := loadSegment(ctx, ws, state.Seg)
		if gerr != nil {
			return rep, fmt.Errorf("graph: the segment %s the catalog points at is unusable: %w", state.Seg, gerr)
		}
		for i := 0; i < oldSeg.N(); i++ {
			if _, err := in.of(oldSeg.Key(i)); err != nil {
				oldSeg.close()
				return rep, err
			}
		}
		for i := 0; i < oldSeg.N(); i++ {
			nbr, cnt, nbl := oldSeg.Row(i)
			for k, j := range nbr {
				if int(j) > i {
					edges[pairKey(uint32(i), j)] = edgeVal{int64(cnt[k]), int64(nbl[k])}
				}
			}
		}
		oldSeg.close()
	}
	for pk, d := range pairSum {
		if d.c == 0 && d.nb == 0 {
			continue
		}
		a, err := in.of(pk[0])
		if err != nil {
			return rep, err
		}
		b, err := in.of(pk[1])
		if err != nil {
			return rep, err
		}
		k := pairKey(a, b)
		e := edges[k]
		e.c += d.c
		e.nb += d.nb
		if e.c <= 0 {
			delete(edges, k)
		} else {
			edges[k] = e
		}
		rep.Touched[pk[0]], rep.Touched[pk[1]] = true, true
	}
	if rep.Full {
		// the delta of a full count is the whole graph: nothing to compare with
		rep.Touched = map[string]bool{}
	}
	segMerge := time.Since(ts)

	// --- catalog: entity rows, contribution rows, state, segment (one transaction)
	tcat := time.Now()
	st := state
	st.AliasSig, st.Algo = sig, algoVersion+fmt.Sprint(p.MaxWindowKeys)
	st.SegSeq = state.SegSeq + 1
	counts := map[string][2]uint32{}
	var segDur time.Duration
	err = ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if rep.Full {
			if _, err := tx.DeleteRows(root, catalog.TableEntity, ""); err != nil {
				return err
			}
			if _, err := tx.DeleteRows(root, catalog.TableMeta, metaContribPfx); err != nil {
				return err
			}
			st.Entities, st.Windows, st.Blobs = 0, 0, 0
		}
		keys := make([]string, 0, len(entSum))
		for k := range entSum {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			a := entSum[k]
			if a.zero() {
				continue // the blob changed but this entity did not: its row and the community graph stay as they are
			}
			row, err := catalog.GetEntity(tx, root, k)
			exists := err == nil
			if err != nil && !errors.Is(err, catalog.ErrNotFound) {
				return err
			}
			applyEnt(&row, k, a)
			switch {
			case row.Atoms <= 0 && row.Blobs <= 0:
				if exists {
					if err := tx.DeleteRow(root, catalog.TableEntity, k); err != nil {
						return err
					}
					st.Entities--
				}
				counts[k] = [2]uint32{}
			default:
				if row.Atoms < 0 || row.Blobs < 0 {
					return fmt.Errorf("graph: entity %q went negative (atoms %d, blobs %d): the counters do not match the mention sets", k, row.Atoms, row.Blobs)
				}
				if !exists {
					st.Entities++
				}
				if err := catalog.PutEntity(tx, root, row); err != nil {
					return err
				}
				atoms, err := toU32(int64(row.Atoms), "entity atoms")
				if err != nil {
					return err
				}
				blobs, err := toU32(int64(row.Blobs), "entity blobs")
				if err != nil {
					return err
				}
				counts[k] = [2]uint32{atoms, blobs}
			}
			rep.Touched[k] = true
		}
		for _, h := range dead {
			if err := tx.DeleteRow(root, catalog.TableMeta, metaContribPfx+h); err != nil {
				return err
			}
		}
		for _, h := range sets {
			if !liveSet[h] {
				if err := tx.DeleteRow(root, catalog.TableMention, h); err != nil {
					return err
				}
				if err := tx.DeleteRow(root, catalog.TableMeta, metaVerPfx+h); err != nil {
					return err
				}
				if err := feed.DropWanted(tx, root, h); err != nil {
					return err
				}
			}
		}
		for _, h := range add {
			if err := tx.PutRow(root, catalog.TableMeta, metaContribPfx+h, []byte(vers[h])); err != nil {
				return err
			}
		}
		st.Windows += winDelta
		st.Blobs += len(add) - len(dead)

		// segment: nodes are the interned keys that still have an edge
		tseg := time.Now()
		used := map[uint32]bool{}
		for k := range edges {
			a, b := unpair(k)
			used[a], used[b] = true, true
		}
		order := make([]string, 0, len(used))
		for id := range used {
			order = append(order, in.names[id])
		}
		sort.Strings(order)
		newIdx := make(map[string]uint32, len(order))
		for i, k := range order {
			newIdx[k] = uint32(i)
		}
		nodes := make([]node, len(order))
		for i, k := range order {
			c, ok := counts[k]
			if !ok {
				row, err := catalog.GetEntity(tx, root, k)
				if err != nil {
					return fmt.Errorf("graph: pair endpoint %q has no entity row: %w", k, err)
				}
				if c[0], err = toU32(int64(row.Atoms), "entity atoms"); err != nil {
					return err
				}
				if c[1], err = toU32(int64(row.Blobs), "entity blobs"); err != nil {
					return err
				}
			}
			nodes[i] = node{Key: k, Windows: c[0], Blobs: c[1]}
		}
		es := make([]edge, 0, len(edges))
		for k, e := range edges {
			ka, kb := unpair(k)
			cnt, err := toU32(e.c, "pair windows")
			if err != nil {
				return err
			}
			nb, err := toU32(e.nb, "pair blobs")
			if err != nil {
				return err
			}
			es = append(es, edge{A: newIdx[in.names[ka]], B: newIdx[in.names[kb]], Cnt: cnt, Blobs: nb})
		}
		data, err := encodeSegment(nodes, es)
		if err != nil {
			return err
		}
		if st.Seg, err = ws.Blobs.Put(ctx, data); err != nil {
			return err
		}
		rep.SegBytes = int64(len(data))
		segDur = time.Since(tseg)
		st.Nodes, st.Edges = len(nodes), len(es)
		return putState(tx, root, st)
	})
	if err != nil {
		return rep, err
	}
	rep.CatalogDur = time.Since(tcat) - segDur
	rep.SegmentDur = segMerge + segDur
	rep.Live = st.Blobs
	rep.Entities, rep.Windows, rep.Nodes, rep.Edges, rep.SegSeq = st.Entities, st.Windows, st.Nodes, st.Edges, st.SegSeq
	rep.EntTouched = len(rep.Touched)
	rep.OldPart = state.Part
	rep.TotalDur = time.Since(t0)
	return rep, nil
}

// SetVersions returns the pipeline version of the mention set of every blob
// that has one (the density level is part of it).
func SetVersions(ctx context.Context, ws *knowledge.Workspace) (map[string]string, error) {
	out := map[string]string{}
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		rows, err := tx.ScanRows(ws.RootID, catalog.TableMeta, catalog.RowFilter{Prefix: metaVerPfx})
		for _, r := range rows {
			out[strings.TrimPrefix(r.Key, metaVerPfx)] = string(r.Val)
		}
		return err
	})
	return out, err
}
