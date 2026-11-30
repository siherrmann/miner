package index

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

// ms renders a duration rounded to the millisecond.
func ms(d time.Duration) string { return d.Round(time.Millisecond).String() }

// Text renders the report for the terminal.
func (r Report) Text() string {
	var b strings.Builder
	c := r.Code
	mode := "incremental"
	if c.Full {
		mode = "full (" + c.Reason + ")"
	}
	fmt.Fprintf(&b, "symbol index %s: walked %d, stat-matched %d, hashed %d: +%d ~%d -%d moved %d, %d violation(s); parsed %d, purged %d, moved %d; written: %v (delta %v, compacted %v)\n",
		mode, c.Scan.Walked, c.Scan.Statted, c.Scan.Hashed, c.Scan.Count("add"), c.Scan.Count("modify"), c.Scan.Count("delete"), c.Scan.Count("move"),
		len(c.Scan.Violations), c.Parsed, c.Purged, c.Moved, c.Saved, c.Delta, c.Compacted)
	for _, v := range c.Scan.Violations {
		fmt.Fprintf(&b, "  SEALED, not applied: %s\n", v.Path)
	}
	g := r.Graph
	fmt.Fprintf(&b, "levels (documents): struct %d, ents %d, embed %d\n", g.Levels["struct"], g.Levels["ents"], g.Levels["embed"])
	fmt.Fprintf(&b, "documents: %d outline, %d code; derived now %d (%d re-derived from their stored set without a parse, %d lowered; the rest was current)\n",
		g.KnowDocs, g.CodeDocs, g.Derived, g.Completed, g.Lowered)
	fmt.Fprintf(&b, "atoms %d (%d unique): entities of %d from the cache, %d open (no entities handed in yet); mentions stored %d (entity spans %d, dropped %d); %d cache row(s) retracted\n",
		g.Pub.Atoms, g.Pub.UniqueAtoms, g.Pub.CacheHits, g.Pub.OpenAtoms, g.Pub.Mentions, g.Pub.ModelSpans, g.Pub.Dropped, g.AtomsDropped)
	cm := "incremental"
	if g.Sync.Full {
		cm = "full (" + g.Sync.Reason + ")"
	}
	fmt.Fprintf(&b, "counters: %s; +%d / -%d blobs, %d blobs counted, %d entities, %d windows\n", cm, g.Sync.Added, g.Sync.Retracted, g.Sync.Live, g.Sync.Entities, g.Sync.Windows)
	fmt.Fprintf(&b, "segment #%d: %d nodes, %d edges, %d bytes\n", g.Sync.SegSeq, g.Sync.Nodes, g.Sync.Edges, g.Sync.SegBytes)
	if g.CommRan {
		cc := g.Comm
		start := "cold"
		if cc.Warm {
			start = fmt.Sprintf("warm (%d touched)", cc.Touched)
		}
		fmt.Fprintf(&b, "communities: %s, graph %d nodes / %d edges -> %d fine (Q %.3f), %d coarse (Q %.3f); %d common nodes kept their ID: fine %.1f%%, coarse %.1f%%\n",
			start, cc.Nodes, cc.Edges, cc.Fine, cc.ModFine, cc.Coarse, cc.ModCoarse, cc.Common, 100*cc.SameFine, 100*cc.SameCoarse)
	}
	switch {
	case r.EmbedRan:
		e := r.Embed
		fmt.Fprintf(&b, "retrieval index: %d blobs, %d chunks, %d vectors (%d atoms without one), %d terms, %d entities, %d exact nodes / %d edges %v (%d relations unresolved), %d bytes\n"+
			"retrieval time: read %s | lexical %s | vectors %s | total %s\n", e.Blobs, e.Chunks, e.Vectors, e.Open, e.Terms, e.Entities, e.XNodes, e.XEdges, e.XByType, e.Unresolved, e.Bytes,
			ms(e.ReadDur), ms(e.LexDur), ms(e.VecDur), ms(e.TotalDur))
	case r.EmbedCurrent:
		b.WriteString("retrieval index: current\n")
	case r.EmbedDropped:
		b.WriteString("retrieval index: retracted (no folder is at level embed)\n")
	}
	switch rc := r.Recall; {
	case rc.Built:
		fmt.Fprintf(&b, "recall cloud: %d rows of %d units, width %d, %d clusters, %d MB\n"+
			"recall time: center %s | multiplicity %s | hubness %s | background %s | e-means %s | persist %s | total %s\n",
			rc.Rows, rc.Units, rc.Width, rc.Clusters, rc.Bytes>>20, ms(rc.CenterDur), ms(rc.MultiplicityDur), ms(rc.HubnessDur), ms(rc.BackgroundDur),
			ms(rc.ClustersDur), ms(rc.PersistDur), ms(rc.TotalDur))
	case rc.Current:
		b.WriteString("recall cloud: current\n")
	case r.RecallPending != "":
		fmt.Fprintf(&b, "recall cloud: waits for %s\n", r.RecallPending)
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	fmt.Fprintf(&b, "go memory: peak heap %d MB, obtained from the OS %d MB\n", mem.HeapSys>>20, mem.Sys>>20)
	fmt.Fprintf(&b, "time: scan %s | symbol parse %s | symbol save %s | entities: parse %s, catalog %s, csr %s, louvain %s | graph %s | total %s\n",
		ms(c.ScanDur), ms(c.ParseDur), ms(c.SaveDur), ms(g.ParseDur), ms(g.CatalogDur), ms(g.CSRDur), ms(g.LouvainDur), ms(g.TotalDur), ms(r.Total))
	return b.String()
}
