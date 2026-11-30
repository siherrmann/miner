// Package graph derives the entity graph of the knowledge workspace: the
// structure of every document (the sections of its headings, outline.go), its
// mention set (grammar entities and the entities handed in for its atoms), the
// entity counters and pair counts summed over the live blobs, the co-occurrence
// segment and its two-level Louvain communities; and it reads them back for the
// query path.
package graph

import (
	"context"
	"fmt"
	"sort"

	"github.com/siherrmann/miner/core/knowledge"
)

// Graph is an opened view of the current segment and partition.
type Graph struct {
	State State
	Seg   *Segment
	Part  *Partition
}

// Open opens the current graph of ws (Seg/Part nil if not built yet).
func Open(ctx context.Context, ws *knowledge.Workspace) (*Graph, error) {
	st, err := loadState(ctx, ws)
	if err != nil {
		return nil, err
	}
	g := &Graph{State: st}
	if st.Seg == "" {
		return g, nil
	}
	if g.Seg, err = loadSegment(ctx, ws, st.Seg); err != nil {
		return nil, err
	}
	if st.Part != "" {
		if g.Part, err = loadPartition(ctx, ws, st.Part); err != nil {
			g.Seg.close()
			return nil, err
		}
		switch {
		case g.Part.SegSeq != st.SegSeq:
			g.Part = nil
		case len(g.Part.Fine) != g.Seg.N():
			g.Seg.close()
			return nil, fmt.Errorf("graph: partition of %d nodes for a segment of %d", len(g.Part.Fine), g.Seg.N())
		}
	}
	return g, nil
}

// Close releases the segment. It cannot fail, see Segment.close.
func (g *Graph) Close() { g.Seg.close() }

// Community is one group of the partition.
type Community struct {
	ID      uint32
	Parent  uint32
	Size    int
	Members []string // keys, most frequent first (at most the limit)
}

// Communities lists the communities of a level ("fine" or "coarse"), largest
// first, each with its top members by window count.
func (g *Graph) Communities(level string, topMembers int) []Community {
	if g.Part == nil || g.Seg == nil {
		return nil
	}
	ids, sizes := g.Part.Fine, g.Part.Size
	if level == "coarse" {
		ids, sizes = g.Part.Coarse, g.Part.CoarseSize
	}
	byID := map[uint32][]int{}
	for i, id := range ids {
		if id != 0 {
			byID[id] = append(byID[id], i)
		}
	}
	var out []Community
	for id, ms := range byID {
		sort.Slice(ms, func(a, b int) bool {
			wa, wb := g.Seg.windows(ms[a]), g.Seg.windows(ms[b])
			if wa != wb {
				return wa > wb
			}
			return ms[a] < ms[b]
		})
		c := Community{ID: id, Size: sizes[id]}
		if level != "coarse" {
			c.Parent = g.Part.Parent[id]
		}
		for _, m := range ms[:min(topMembers, len(ms))] {
			c.Members = append(c.Members, g.Seg.Key(m))
		}
		out = append(out, c)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Size != out[b].Size {
			return out[a].Size > out[b].Size
		}
		return out[a].ID < out[b].ID
	})
	return out
}
