package graph

import (
	"sort"
)

// wGraph is an undirected weighted graph in CSR form (every edge is in the row
// of both ends). Self[i] is the weight of the edges inside node i (a node of an
// aggregated level); K[i] its weighted degree (self loops count twice).
type wGraph struct {
	N    int
	Off  []int
	Adj  []int32
	W    []float64
	Self []float64
	K    []float64
	M2   float64 // sum of K = twice the total edge weight
}

// newWGraph builds the CSR graph from undirected edges (a, b, w) with a != b.
func newWGraph(n int, a, b []int32, w []float64) *wGraph {
	g := &wGraph{N: n, Off: make([]int, n+1), Self: make([]float64, n), K: make([]float64, n)}
	for i := range a {
		g.Off[a[i]+1]++
		g.Off[b[i]+1]++
	}
	for i := 0; i < n; i++ {
		g.Off[i+1] += g.Off[i]
	}
	g.Adj = make([]int32, g.Off[n])
	g.W = make([]float64, g.Off[n])
	pos := append([]int(nil), g.Off[:n]...)
	for i := range a {
		g.Adj[pos[a[i]]], g.W[pos[a[i]]] = b[i], w[i]
		pos[a[i]]++
		g.Adj[pos[b[i]]], g.W[pos[b[i]]] = a[i], w[i]
		pos[b[i]]++
		g.K[a[i]] += w[i]
		g.K[b[i]] += w[i]
	}
	for i := 0; i < n; i++ {
		g.M2 += g.K[i]
	}
	return g
}

// modularity of a labelling with resolution gamma (Reichardt-Bornholdt form).
func (g *wGraph) modularity(label []int32, gamma float64) float64 {
	if g.M2 == 0 {
		return 0
	}
	in := map[int32]float64{}
	tot := map[int32]float64{}
	for i := 0; i < g.N; i++ {
		c := label[i]
		tot[c] += g.K[i]
		in[c] += 2 * g.Self[i]
		for p := g.Off[i]; p < g.Off[i+1]; p++ {
			if label[g.Adj[p]] == c {
				in[c] += g.W[p]
			}
		}
	}
	q := 0.0
	for c, t := range tot {
		q += in[c]/g.M2 - gamma*(t/g.M2)*(t/g.M2)
	}
	return q
}

// The bounds of a Louvain run: sweeps of the local move per level, the smallest
// gain that moves a node, and the levels of aggregation.
const (
	louvainMaxPass   = 50
	louvainMinGain   = 1e-9
	louvainMaxLevels = 20
)

// louvain partitions g by modularity maximization with resolution gamma
// (greater gamma, smaller communities). init, if not nil, is the starting
// labelling of the nodes (a warm start: the previous partition, new nodes in
// labels of their own) and active, if not nil, marks the only nodes examined in
// the first sweep; a node whose move changes a neighbour's best choice puts that
// neighbour back on the list. A warm start is refinement only: the previous
// communities are kept as they are, only nodes move between them (no merging at
// higher levels; a full run does that). With init == nil the run starts from singletons
// and examines every node. The result is a dense labelling 0..k-1. The run is
// deterministic: nodes are visited in index order and ties go to the smaller
// label.
func louvain(g *wGraph, gamma float64, init []int32, active []bool) []int32 {
	n := g.N
	if n == 0 {
		return nil
	}
	cur := g
	// orig[i] = node of the current level containing original node i
	orig := make([]int32, n)
	for i := range orig {
		orig[i] = int32(i)
	}
	var lab []int32
	warm := init != nil
	if warm {
		lab = densify(init)
	}
	act := active
	for level := 0; level < louvainMaxLevels; level++ {
		comm, moved := localMove(cur, gamma, lab, act)
		lab, act = nil, nil
		if level > 0 && !moved {
			break
		}
		comm = densify(comm)
		k := int32(0)
		for _, c := range comm {
			if c+1 > k {
				k = c + 1
			}
		}
		for i := range orig {
			orig[i] = comm[orig[i]]
		}
		if warm {
			break // a warm start only repairs the previous partition around the changed nodes
		}
		if int(k) == cur.N {
			break
		}
		cur = aggregate(cur, comm, int(k))
	}
	return orig
}

// densify renumbers labels to 0..k-1 in order of first appearance.
func densify(l []int32) []int32 {
	m := map[int32]int32{}
	out := make([]int32, len(l))
	for i, c := range l {
		d, ok := m[c]
		if !ok {
			d = int32(len(m)) // #nosec G115 -- len(m) <= len(l), one label per node of a segment, at most maxSegNodes (checkNodes)
			m[c] = d
		}
		out[i] = d
	}
	return out
}

// localMove is phase one: move nodes between communities while modularity
// grows. start is the initial labelling (dense, or nil for singletons).
func localMove(g *wGraph, gamma float64, start []int32, active []bool) (comm []int32, moved bool) {
	n := g.N
	comm = make([]int32, n)
	if start != nil {
		copy(comm, start)
	} else {
		for i := range comm {
			comm[i] = int32(i)
		}
	}
	tot := make([]float64, n+1)
	for i := 0; i < n; i++ {
		if int(comm[i]) >= len(tot) {
			tot = append(tot, make([]float64, int(comm[i])-len(tot)+1)...)
		}
		tot[comm[i]] += g.K[i]
	}
	act := make([]bool, n)
	if active != nil {
		copy(act, active)
	} else {
		for i := range act {
			act[i] = true
		}
	}
	w2c := make([]float64, len(tot))
	var touched []int32
	for pass := 0; pass < louvainMaxPass; pass++ {
		changed := false
		for i := 0; i < n; i++ {
			if !act[i] {
				continue
			}
			act[i] = false
			ci := comm[i]
			touched = touched[:0]
			for p := g.Off[i]; p < g.Off[i+1]; p++ {
				c := comm[g.Adj[p]]
				if w2c[c] == 0 {
					touched = append(touched, c)
				}
				w2c[c] += g.W[p]
			}
			ki := g.K[i]
			tot[ci] -= ki
			best, bestGain := ci, w2c[ci]-gamma*tot[ci]*ki/g.M2
			for _, c := range touched {
				gain := w2c[c] - gamma*tot[c]*ki/g.M2
				if gain > bestGain+louvainMinGain || (best != ci && gain > bestGain-louvainMinGain && c < best) {
					best, bestGain = c, gain
				}
			}
			tot[best] += ki
			for _, c := range touched {
				w2c[c] = 0
			}
			w2c[ci] = 0
			if best != ci {
				comm[i] = best
				changed, moved = true, true
				for p := g.Off[i]; p < g.Off[i+1]; p++ {
					if j := g.Adj[p]; comm[j] != best {
						act[j] = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	return comm, moved
}

// aggregate builds the graph whose nodes are the k communities of g.
func aggregate(g *wGraph, comm []int32, k int) *wGraph {
	type pair struct {
		a, b int32
	}
	members := make([][]int32, k)
	for i, c := range comm {
		members[c] = append(members[c], int32(i))
	}
	ng := &wGraph{N: k, Off: make([]int, k+1), Self: make([]float64, k), K: make([]float64, k)}
	scratch := make([]float64, k)
	var touched []int32
	for c := 0; c < k; c++ {
		touched = touched[:0]
		self := 0.0
		for _, i := range members[c] {
			self += g.Self[i]
			for p := g.Off[i]; p < g.Off[i+1]; p++ {
				d := comm[g.Adj[p]]
				if int(d) == c {
					self += g.W[p] / 2 // seen from both ends
					continue
				}
				if scratch[d] == 0 {
					touched = append(touched, d)
				}
				scratch[d] += g.W[p]
			}
		}
		sort.Slice(touched, func(x, y int) bool { return touched[x] < touched[y] })
		ng.Self[c] = self
		deg := 2 * self
		for _, d := range touched {
			ng.Adj = append(ng.Adj, d)
			ng.W = append(ng.W, scratch[d])
			deg += scratch[d]
			scratch[d] = 0
		}
		ng.K[c] = deg
		ng.Off[c+1] = len(ng.Adj)
	}
	for _, kk := range ng.K {
		ng.M2 += kk
	}
	return ng
}
