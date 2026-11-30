package retr

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/siherrmann/miner/core/graph"
)

// Params are the numbers of the pipeline.
type Params struct {
	RRFk  float64 // reciprocal rank fusion constant
	ListN int     // length of the BM25 and EG2 lists that are fused
}

// defaultParams are the defaults (RRF k=60, as in variant R0 of baseline/S6-report.md).
func defaultParams() Params { return Params{RRFk: 60, ListN: 100} }

// BudgetStandard is the depth of the fused lists: the lists the fusion works on
// are this deep.
const BudgetStandard = 100

// Options of a query.
type Options struct {
	K int
	// Budget is the depth of the BM25 and vector lists that are fused (default 100).
	Budget int
	// Vector is the embedding of the question (made by the caller with the embedder the index was built with; the miner embeds nothing). nil: the question is
	// ranked by BM25 alone and the result says so (Result.Dense == false). VectorSig is the signature of that embedder; when it is not empty it has to be the index's.
	Vector    []float32
	VectorSig string
	Params
}

// Atom is one hit: where it is, why it is in the list and its text.
type Atom struct {
	Rank  int
	Chunk int
	Path  string
	Line  int
	Start int
	End   int
	Score float64
	Why   []string
	Text  string
	Test  bool
}

// Group is a community frame of the result: a community of the entity graph that
// holds one of the atoms of the result.
type Group struct {
	Fine    uint32
	Coarse  uint32
	Size    int
	Members []string
	// CoarseMembers are the main entities of the coarse community above it: the
	// broad frame of the topic.
	CoarseMembers []string
	Atoms         []int // ranks of the atoms of the answer that belong to it
}

// Result is the answer to a question: a ranked list of atoms with their
// provenance and the community frames they fall in.
type Result struct {
	Question string
	Atoms    []Atom
	Groups   []Group
	BM25     time.Duration // lexical scoring and the top list
	KNN      time.Duration // flat vector search plus mapping vectors to chunks
	Search   time.Duration
	Total    time.Duration
	// Lists holds the ranked chunk lists of the stages ("bm25", "vec" and the
	// fused ranking "fused"), for the evaluation.
	Lists map[string][]int
	// Dense tells whether the vector channel took part (false: no question vector was given, or the index has no vectors).
	Dense bool
}

// qstate is the scoring state of one question: the fused score and the reasons of
// every candidate chunk.
type qstate struct {
	rrf map[int]float64
	why map[int][]string
}

// Query answers one question. There is one path and no rule on the question:
// BM25 and the vector search (flat, on the question vector the caller hands in) each rank the atoms, and
// the two rankings are fused with equal weights (reciprocal rank fusion).
func (x *Index) Query(ctx context.Context, q string, o Options) (*Result, error) {
	t0 := time.Now()
	if o.K <= 0 {
		o.K = 10
	}
	if o.Budget <= 0 {
		o.Budget = BudgetStandard
	}
	if o.Params == (Params{}) {
		o.Params = defaultParams()
	}
	o.ListN = max(o.ListN, o.Budget) // the lists the fusion works on are as deep as the budget
	res := &Result{Question: q, Lists: map[string][]int{}}
	s := &qstate{rrf: map[int]float64{}, why: map[int][]string{}}

	ts := time.Now()
	bmList := top(x.lex.score(q), o.ListN)
	for r, h := range bmList {
		s.why[h.Chunk] = append(s.why[h.Chunk], fmt.Sprintf("bm25 #%d", r+1))
	}
	res.BM25 = time.Since(ts)
	tk := time.Now()
	egList, err := x.denseList(o.Vector, o.VectorSig, o.ListN)
	if err != nil {
		return nil, err
	}
	res.Dense = o.Vector != nil && x.flat != nil
	for r, h := range egList {
		s.why[h.Chunk] = append(s.why[h.Chunk], fmt.Sprintf("vec #%d", r+1))
	}
	res.KNN = time.Since(tk)
	res.Search = time.Since(ts)
	res.Lists["bm25"], res.Lists["vec"] = hitChunks(bmList), hitChunks(egList)

	for r, h := range bmList {
		s.rrf[h.Chunk] += 1 / (o.RRFk + float64(r+1))
	}
	for r, h := range egList {
		s.rrf[h.Chunk] += 1 / (o.RRFk + float64(r+1))
	}
	res.Lists["fused"] = rankedChunks(s.rrf, max(200, o.Budget))
	x.groups(res, s.rrf)
	x.fill(ctx, res, s.rrf, s, o.K)
	res.Total = time.Since(t0)
	return res, nil
}

// hitChunks returns the chunks of a hit list in order, each once.
func hitChunks(hs []Hit) []int {
	out := make([]int, 0, len(hs))
	seen := map[int]bool{}
	for _, h := range hs {
		if !seen[h.Chunk] {
			seen[h.Chunk] = true
			out = append(out, h.Chunk)
		}
	}
	return out
}

// rankedChunks returns the n chunks with the highest score, best first (ties: the
// lower chunk first).
func rankedChunks(m map[int]float64, n int) []int {
	type kv struct {
		c int
		v float64
	}
	xs := make([]kv, 0, len(m))
	for c, v := range m {
		xs = append(xs, kv{c, v})
	}
	sort.Slice(xs, func(i, j int) bool {
		if xs[i].v != xs[j].v {
			return xs[i].v > xs[j].v
		}
		return xs[i].c < xs[j].c
	})
	if len(xs) > n {
		xs = xs[:n]
	}
	out := make([]int, len(xs))
	for i, e := range xs {
		out[i] = e.c
	}
	return out
}

// vecChunks lists the chunks that share each vector.
func (x *Index) vecChunks() [][]uint32 {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.vc == nil {
		x.vc = make([][]uint32, len(x.D.VecHash))
		for c, ch := range x.D.Chunks {
			x.vc[ch.Vec] = append(x.vc[ch.Vec], uint32(c))
		}
	}
	return x.vc
}

// fill turns a score map into the ranked atom list of the result (the first K).
func (x *Index) fill(ctx context.Context, res *Result, score map[int]float64, s *qstate, k int) {
	cs := rankedChunks(score, k)
	for r, c := range cs {
		a := Atom{Rank: r + 1, Chunk: c, Path: x.path(c), Start: int(x.D.Chunks[c].Start), End: int(x.D.Chunks[c].End),
			Score: score[c], Why: s.why[c], Test: x.D.Blobs[x.D.Chunks[c].Blob].Test}
		if txt, line, err := x.text(ctx, c); err == nil {
			a.Text, a.Line = txt, line
		}
		res.Atoms = append(res.Atoms, a)
	}
	for gi := range res.Groups {
		res.Groups[gi].Atoms = nil
	}
	for _, a := range res.Atoms {
		for gi := range res.Groups {
			if x.inGroup(a.Chunk, res.Groups[gi].Fine) {
				res.Groups[gi].Atoms = append(res.Groups[gi].Atoms, a.Rank)
			}
		}
	}
	// the frames of the answer are the communities that hold one of its atoms
	kept := res.Groups[:0]
	for _, g := range res.Groups {
		if len(g.Atoms) > 0 {
			kept = append(kept, g)
		}
	}
	res.Groups = kept
}

// --- communities (the frame of the result) ---

// fineOf returns the fine community that holds most of the entities of chunk c
// (0: none).
func (x *Index) fineOf(c int) uint32 {
	if x.g.Part == nil {
		return 0
	}
	votes := map[uint32]int{}
	for _, e := range x.chunkEntities(c) {
		if x.hub[e] || x.entSeg[e] < 0 {
			continue
		}
		if id := x.g.Part.Fine[x.entSeg[e]]; id != 0 {
			votes[id]++
		}
	}
	var best uint32
	bn := 0
	for id, n := range votes {
		if n > bn || (n == bn && id < best) {
			best, bn = id, n
		}
	}
	return best
}

// inGroup reports whether chunk c belongs to the fine community fine (0: none).
func (x *Index) inGroup(c int, fine uint32) bool { return fine != 0 && x.fineOf(c) == fine }

// groups lists the communities of the candidate atoms, best first (a community
// ranks by its two best atoms), with the coarse community above it and its main
// members. It is the same for every question: no rule decides whether a frame is
// offered. Only the communities that hold one of the returned atoms are kept
// (fill).
func (x *Index) groups(res *Result, score map[int]float64) {
	if x.g.Part == nil {
		return
	}
	best := map[uint32][]float64{}
	for _, c := range rankedChunks(score, 200) {
		if f := x.fineOf(c); f != 0 {
			best[f] = append(best[f], score[c])
		}
	}
	type gs struct {
		id uint32
		v  float64
	}
	var all []gs
	for id, vs := range best {
		sort.Sort(sort.Reverse(sort.Float64Slice(vs)))
		v := vs[0]
		if len(vs) > 1 {
			v += vs[1]
		}
		all = append(all, gs{id, v})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].v != all[j].v {
			return all[i].v > all[j].v
		}
		return all[i].id < all[j].id
	})
	comms := map[uint32]graph.Community{}
	for _, c := range x.communityList() {
		comms[c.ID] = c
	}
	coarse := map[uint32]graph.Community{}
	for _, c := range x.coarseList() {
		coarse[c.ID] = c
	}
	for i, g := range all {
		if i >= 8 {
			break
		}
		c := comms[g.id]
		res.Groups = append(res.Groups, Group{Fine: g.id, Coarse: c.Parent, Size: c.Size, Members: c.Members, CoarseMembers: coarse[c.Parent].Members})
	}
}

// denseList is the vector ranking of a question vector: the n best vectors, each as the chunks that share it (equal texts share one vector), best first. A nil vector, or an
// index without vectors, gives an empty list (BM25 alone). A vector of another signature or dimension than the index's is an error: it would rank without meaning.
func (x *Index) denseList(qv []float32, sig string, n int) ([]Hit, error) {
	if qv == nil || x.flat == nil {
		return nil, nil
	}
	if sig != "" && sig != x.D.Embedder {
		return nil, fmt.Errorf("retr: the index holds vectors of %q, the question vector is of %q (embed the question with the embedder the index was built with)", x.D.Embedder, sig)
	}
	if len(qv) != x.D.Dim {
		return nil, fmt.Errorf("retr: the question vector has %d values, the index %d", len(qv), x.D.Dim)
	}
	idx, vals, err := x.flat.search(x.flat.fitQuery(qv), min(n, flatKMax))
	if err != nil {
		return nil, err
	}
	var out []Hit
	vc := x.vecChunks()
	for r, vi := range idx {
		for _, c := range vc[vi] {
			out = append(out, Hit{int(c), vals[r]})
		}
	}
	return out, nil
}
