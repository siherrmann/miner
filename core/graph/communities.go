package graph

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"time"
)

// Params are the tuning constants of the graph. They are plain numbers with a
// documented meaning; none is learned.
type Params struct {
	// Resolutions of the two Louvain levels (plan section 7, decision 2): the
	// fine one yields readable groups, the coarse one the parents of the
	// iterative deepening.
	GammaFine   float64
	GammaCoarse float64
	// MinNodeWindows: an entity seen in fewer windows is not a node of the
	// community graph (one sighting links nothing).
	MinNodeWindows int
	// Hub damping (plan 2.4): an entity in more than HubSoft of all windows has
	// its edge weights scaled down linearly, to zero at HubHard. Only used when
	// the corpus has at least HubMinWindows windows.
	HubSoft, HubHard float64
	HubMinWindows    int64
	// DirtyFull: when more than this fraction of the nodes was touched by the
	// last update the partition is recomputed from scratch, else the previous
	// partition is the warm start and only touched nodes are re-examined.
	DirtyFull float64
	// MaxWindowKeys caps the entities of one window that form pairs (the
	// highest scoring ones), so a long list cannot create a quadratic number of
	// edges.
	MaxWindowKeys int
}

// defaultParams returns the standard parameters.
func defaultParams() Params {
	return Params{GammaFine: 1.0, GammaCoarse: 0.5, MinNodeWindows: 2, HubSoft: 0.01, HubHard: 0.05, HubMinWindows: 100,
		DirtyFull: 0.30, MaxWindowKeys: 48}
}

// built is the weighted community graph derived from a segment.
type built struct {
	G     *wGraph
	Node  []int32 // community-graph node -> segment node
	Index []int32 // segment node -> community-graph node, -1 if not a node
}

// damp is the factor of the hub damping of an entity in windows of total windows.
func (p Params) damp(windows int, total int64) float64 {
	if total < p.HubMinWindows {
		return 1
	}
	f := float64(windows) / float64(total)
	switch {
	case f <= p.HubSoft:
		return 1
	case f >= p.HubHard:
		return 0
	}
	return (p.HubHard - f) / (p.HubHard - p.HubSoft)
}

// buildWGraph turns the counts of a segment into the weighted graph Louvain
// runs on. The weight of a pair is its positive pointwise mutual information
// ln(N*c_ab/(c_a*c_b)) (N = number of windows), times ln(1+c_ab) so a single
// sighting weighs less than a repeated one, times the hub damping of both ends.
func buildWGraph(seg *Segment, totalWindows int64, p Params) *built {
	n := seg.N()
	b := &built{Index: make([]int32, n)}
	damp := make([]float64, n)
	for i := 0; i < n; i++ {
		b.Index[i] = -1
		if seg.windows(i) >= p.MinNodeWindows {
			if d := p.damp(seg.windows(i), totalWindows); d > 0 {
				damp[i] = d
				b.Index[i] = int32(len(b.Node)) // #nosec G115 -- len(b.Node) <= i < seg.N() <= maxSegNodes (checkNodes)
				b.Node = append(b.Node, int32(i))
			}
		}
	}
	var ea, eb []int32
	var ew []float64
	N := float64(totalWindows)
	for _, i := range b.Node {
		nbr, cnt, _ := seg.Row(int(i))
		for k, j := range nbr {
			if int32(j) <= i || b.Index[j] < 0 { // #nosec G115 -- parseSegment checked j < seg.N() <= maxSegNodes
				continue
			}
			c := float64(cnt[k])
			pmi := math.Log(N * c / (float64(seg.windows(int(i))) * float64(seg.windows(int(j)))))
			if pmi <= 0 {
				continue
			}
			w := pmi * math.Log1p(c) * damp[i] * damp[j]
			if w <= 1e-9 {
				continue
			}
			ea, eb, ew = append(ea, b.Index[i]), append(eb, b.Index[j]), append(ew, w)
		}
	}
	b.G = newWGraph(len(b.Node), ea, eb, ew)
	return b
}

// Partition is the two-level community assignment of the nodes of one segment.
// IDs are persistent: an update keeps the ID of a community that survives, and
// 0 means "not a node of the community graph". Parent maps a fine community to
// the coarse community holding most of its members.
type Partition struct {
	SegSeq     uint64
	NextFine   uint32
	NextCoarse uint32
	Fine       []uint32 // by segment node
	Coarse     []uint32
	Parent     map[uint32]uint32
	Size       map[uint32]int // fine community -> members
	CoarseSize map[uint32]int
}

// partMagic starts an encoded partition.
const partMagic = "KBPRT001"

// encodePartition encodes p.
func encodePartition(p *Partition) []byte {
	n := len(p.Fine)
	buf := make([]byte, 0, 40+8*n+12*len(p.Parent))
	u32 := func(v uint32) { buf = binary.LittleEndian.AppendUint32(buf, v) }
	u64 := func(v uint64) { buf = binary.LittleEndian.AppendUint64(buf, v) }
	buf = append(buf, partMagic...)
	u64(uint64(n))
	u64(p.SegSeq)
	u32(p.NextFine)
	u32(p.NextCoarse)
	u64(uint64(len(p.Parent)))
	for _, v := range p.Fine {
		u32(v)
	}
	for _, v := range p.Coarse {
		u32(v)
	}
	ids := make([]uint32, 0, len(p.Parent))
	for f := range p.Parent {
		ids = append(ids, f)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, f := range ids {
		u32(f)
		u32(p.Parent[f])
	}
	return buf
}

// decodePartition reads an encoded partition.
func decodePartition(b []byte) (*Partition, error) {
	if len(b) < 40 || string(b[:8]) != partMagic {
		return nil, fmt.Errorf("graph: not a partition")
	}
	n64, np64 := binary.LittleEndian.Uint64(b[8:]), binary.LittleEndian.Uint64(b[32:])
	// both counts are bounded by the size before they are converted and multiplied: no product overflows
	if n64 > uint64(len(b))/8 || np64 > uint64(len(b))/8 {
		return nil, fmt.Errorf("graph: partition is truncated")
	}
	n, np := int(n64), int(np64) // #nosec G115 -- both are at most len(b)/8, checked above
	if len(b) != 40+8*n+8*np {
		return nil, fmt.Errorf("graph: partition is truncated")
	}
	p := &Partition{SegSeq: binary.LittleEndian.Uint64(b[16:]), NextFine: binary.LittleEndian.Uint32(b[24:]),
		NextCoarse: binary.LittleEndian.Uint32(b[28:])}
	off := 40
	rd := func() uint32 { v := binary.LittleEndian.Uint32(b[off:]); off += 4; return v }
	p.Fine, p.Coarse = make([]uint32, n), make([]uint32, n)
	for i := range p.Fine {
		p.Fine[i] = rd()
	}
	for i := range p.Coarse {
		p.Coarse[i] = rd()
	}
	p.Parent = make(map[uint32]uint32, np)
	for i := 0; i < np; i++ {
		f := rd()
		p.Parent[f] = rd()
	}
	p.count()
	return p, nil
}

// count derives the community sizes from the labels.
func (p *Partition) count() {
	p.Size, p.CoarseSize = map[uint32]int{}, map[uint32]int{}
	for i, f := range p.Fine {
		if f != 0 {
			p.Size[f]++
		}
		if c := p.Coarse[i]; c != 0 {
			p.CoarseSize[c]++
		}
	}
}

// CommReport describes one community computation.
type CommReport struct {
	Nodes, Edges     int
	Fine, Coarse     int
	ModFine          float64
	ModCoarse        float64
	Warm             bool
	Touched, NewNode int
	// Common is the number of nodes present in both the previous and the new
	// partition; SameFine/SameCoarse the share of them that kept their ID.
	Common     int
	SameFine   float64
	SameCoarse float64
	Dur        time.Duration
}

// computeCommunities computes the two-level partition of seg. prev (with prevSeg, the
// segment it describes) is the previous result: when few nodes were touched
// (touched = entity keys whose counts or pairs changed) it is the warm start;
// otherwise, or without prev, Louvain starts from singletons. Either way the
// community IDs are matched to the previous ones by overlap, so an unchanged
// group keeps its ID.
func computeCommunities(ctx context.Context, seg *Segment, totalWindows int64, prev *Partition, prevSeg *Segment, touched map[string]bool, p Params) (*Partition, CommReport, error) {
	t0 := time.Now()
	var rep CommReport
	b := buildWGraph(seg, totalWindows, p)
	rep.Nodes, rep.Edges = b.G.N, len(b.G.Adj)/2

	// previous IDs by key
	prevFine := make([]uint32, b.G.N)
	prevCoarse := make([]uint32, b.G.N)
	known := make([]bool, b.G.N)
	if prev != nil && prevSeg != nil {
		for gi, si := range b.Node {
			if pi, ok := prevSeg.Lookup(seg.Key(int(si))); ok && pi < len(prev.Fine) && prev.Fine[pi] != 0 {
				prevFine[gi], prevCoarse[gi], known[gi] = prev.Fine[pi], prev.Coarse[pi], true
			}
		}
	}
	active := make([]bool, b.G.N)
	for gi, si := range b.Node {
		if !known[gi] {
			active[gi] = true
			rep.NewNode++
		} else if touched[seg.Key(int(si))] {
			active[gi] = true
			rep.Touched++
		}
	}
	rep.Touched += rep.NewNode
	// no touched set (a full recount: the alias table or the parameters changed) means
	// that everything may have moved: the communities are computed afresh, and only
	// their IDs are matched with the previous ones
	warm := prev != nil && prevSeg != nil && touched != nil && b.G.N > 0 && float64(rep.Touched) <= p.DirtyFull*float64(b.G.N)
	rep.Warm = warm

	out := &Partition{SegSeq: 0, Fine: make([]uint32, seg.N()), Coarse: make([]uint32, seg.N())}
	if prev != nil {
		out.NextFine, out.NextCoarse = prev.NextFine, prev.NextCoarse
	}
	if out.NextFine == 0 {
		out.NextFine = 1
	}
	if out.NextCoarse == 0 {
		out.NextCoarse = 1
	}
	level := func(gamma float64, prevID []uint32, oldSizes map[uint32]int, next *uint32, dst []uint32) float64 {
		var init []int32
		var act []bool
		if warm {
			init = make([]int32, b.G.N)
			fresh := int32(1 << 30)
			for i := range init {
				if known[i] {
					init[i] = int32(prevID[i]) // #nosec G115 -- a label is only compared for equality (densify); uint32 to int32 is a bijection, so distinct IDs stay distinct
				} else {
					init[i] = fresh
					fresh++
				}
			}
			act = active
		}
		lab := louvain(b.G, gamma, init, act)
		ids := stabilize(lab, prevID, known, oldSizes, next)
		for gi, si := range b.Node {
			dst[si] = ids[gi]
		}
		return b.G.modularity(lab, gamma)
	}
	var fineSizes, coarseSizes map[uint32]int
	if prev != nil {
		fineSizes, coarseSizes = prev.Size, prev.CoarseSize
	}
	rep.ModFine = level(p.GammaFine, prevFine, fineSizes, &out.NextFine, out.Fine)
	rep.ModCoarse = level(p.GammaCoarse, prevCoarse, coarseSizes, &out.NextCoarse, out.Coarse)

	// parent of a fine community: the coarse community with most of its members
	votes := map[uint32]map[uint32]int{}
	for i, f := range out.Fine {
		if f == 0 {
			continue
		}
		if votes[f] == nil {
			votes[f] = map[uint32]int{}
		}
		votes[f][out.Coarse[i]]++
	}
	out.Parent = make(map[uint32]uint32, len(votes))
	for f, v := range votes {
		var best uint32
		bc := -1
		for c, n := range v {
			if n > bc || (n == bc && c < best) {
				best, bc = c, n
			}
		}
		out.Parent[f] = best
	}
	out.count()
	rep.Fine, rep.Coarse = len(out.Size), len(out.CoarseSize)

	// stability against the previous partition
	if prev != nil && prevSeg != nil {
		sf, sc := 0, 0
		for gi, si := range b.Node {
			if !known[gi] {
				continue
			}
			rep.Common++
			if out.Fine[si] == prevFine[gi] {
				sf++
			}
			if out.Coarse[si] == prevCoarse[gi] {
				sc++
			}
		}
		if rep.Common > 0 {
			rep.SameFine, rep.SameCoarse = float64(sf)/float64(rep.Common), float64(sc)/float64(rep.Common)
		}
	}
	rep.Dur = time.Since(t0)
	return out, rep, ctx.Err()
}

// stabilize turns the dense labels of a run into persistent IDs. A new
// community takes the ID of the previous community it overlaps most (greedy by
// overlap, one-to-one, Jaccard at least 0.2); the rest get fresh IDs.
func stabilize(lab []int32, prevID []uint32, known []bool, oldSizes map[uint32]int, next *uint32) []uint32 {
	newSize := map[int32]int{}
	type key struct {
		l  int32
		id uint32
	}
	overlap := map[key]int{}
	for i, l := range lab {
		newSize[l]++
		if known[i] && prevID[i] != 0 {
			overlap[key{l, prevID[i]}]++
		}
	}
	type cand struct {
		k key
		n int
		j float64
	}
	var cs []cand
	for k, n := range overlap {
		os := oldSizes[k.id]
		if os < n {
			os = n
		}
		j := float64(n) / float64(newSize[k.l]+os-n)
		if j >= 0.2 {
			cs = append(cs, cand{k, n, j})
		}
	}
	sort.Slice(cs, func(a, b int) bool {
		if cs[a].j != cs[b].j {
			return cs[a].j > cs[b].j
		}
		if cs[a].k.id != cs[b].k.id {
			return cs[a].k.id < cs[b].k.id
		}
		return cs[a].k.l < cs[b].k.l
	})
	assigned := map[int32]uint32{}
	used := map[uint32]bool{}
	for _, c := range cs {
		if _, ok := assigned[c.k.l]; ok || used[c.k.id] {
			continue
		}
		assigned[c.k.l], used[c.k.id] = c.k.id, true
	}
	labels := make([]int32, 0, len(newSize))
	for l := range newSize {
		labels = append(labels, l)
	}
	sort.Slice(labels, func(i, j int) bool { return labels[i] < labels[j] })
	for _, l := range labels {
		if _, ok := assigned[l]; !ok {
			assigned[l] = *next
			*next++
		}
	}
	ids := make([]uint32, len(lab))
	for i, l := range lab {
		ids[i] = assigned[l]
	}
	return ids
}
