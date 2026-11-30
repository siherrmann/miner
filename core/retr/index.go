package retr

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
)

// OpenOptions of Open.
type OpenOptions struct {
	// Dir is the folder of the project store the catalog paths are relative to
	// (a store path, "" = the project root), for blobs that live only there
	// (store=tree).
	Dir string
	// SearchDim searches only the first SearchDim values of every vector and question (renormalised; Matryoshka search with EmbeddingGemma 2). 0: all stored values, the default.
	SearchDim int
}

// Index is an opened retrieval index: the vectors in memory, the postings,
// the entity postings and the co-occurrence graph with its communities (the
// frame of a result). The exact channel (calls, imports, declarations) is not part
// of the ranking; it is read by Refs.
type Index struct {
	D    *Data
	ws   *knowledge.Workspace
	opt  OpenOptions
	lex  *lexical
	flat *flatIndex
	g    *graph.Graph

	// entity -> node of the co-occurrence segment (-1: none)
	entSeg []int32
	hub    []bool // entities too frequent to carry a community

	mu    sync.Mutex
	cache map[uint32][]byte // blob index -> bytes (small, recently used)
	order []uint32
	vc    [][]uint32 // vector -> chunks that share it
	comm  []graph.Community
	ccomm []graph.Community
}

// coarseList returns the coarse communities with their main members (cached).
func (x *Index) coarseList() []graph.Community {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ccomm == nil && x.g != nil {
		x.ccomm = x.g.Communities("coarse", 8)
	}
	return x.ccomm
}

// communityList returns the fine communities with their main members (cached).
func (x *Index) communityList() []graph.Community {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.comm == nil && x.g != nil {
		x.comm = x.g.Communities("fine", 6)
	}
	return x.comm
}

// Open loads the index object of the workspace, its vectors and the graph.
func Open(ctx context.Context, ws *knowledge.Workspace, o OpenOptions) (*Index, error) {
	m, ok := loadMeta(ctx, ws)
	if !ok {
		return nil, fmt.Errorf("retr: no retrieval index (set a folder to level embed ('update folder PATH --level embed') and run 'index'; the vectors come from the embedder ('list vector --pending', then 'create vector --from'))")
	}
	raw, err := ws.Blobs.Get(ctx, m.Obj)
	if err != nil {
		return nil, fmt.Errorf("retr: index object: %w", err)
	}
	d, err := decode(raw)
	if err != nil {
		return nil, err
	}
	x := &Index{D: d, ws: ws, opt: o, cache: map[uint32][]byte{}}
	if d.Dim > 0 {
		have := make([]bool, len(d.VecHash))
		for i := range have {
			have[i] = true
		}
		for _, i := range d.Missing {
			have[i] = false
		}
		if x.flat, err = newFlatIndex(d.Vec, len(d.VecHash), d.Dim, flatKMax, o.SearchDim, have); err != nil {
			return nil, err
		}
	}
	x.lex = newLexical(d)
	if x.g, err = graph.Open(ctx, ws); err != nil {
		return nil, err
	}
	x.entSeg = make([]int32, len(d.EntKeys))
	x.hub = make([]bool, len(d.EntKeys))
	hubDF := max(50, len(d.Chunks)/50)
	for i, k := range d.EntKeys {
		x.entSeg[i] = -1
		if x.g.Seg != nil {
			if n, ok := x.g.Seg.Lookup(k); ok {
				x.entSeg[i] = int32(n) // #nosec G115 -- a segment holds at most math.MaxInt32 nodes (graph.checkNodes)
			}
		}
		x.hub[i] = int(d.EntOff[i+1]-d.EntOff[i]) > hubDF
	}
	return x, nil
}

// Close frees the vectors and the graph.
func (x *Index) Close() error {
	if x == nil {
		return nil
	}
	if x.g != nil {
		x.g.Close()
	}
	return x.flat.close()
}

// path returns the path of the blob of chunk c.
func (x *Index) path(c int) string { return x.D.Blobs[x.D.Chunks[c].Blob].Path }

// blobBytes returns the bytes of a blob of the index, from the blob store or,
// for the code pipeline, from the working tree (verified against the hash).
func (x *Index) blobBytes(ctx context.Context, bi uint32) ([]byte, error) {
	x.mu.Lock()
	if b, ok := x.cache[bi]; ok {
		x.mu.Unlock()
		return b, nil
	}
	x.mu.Unlock()
	data, err := readBlob(ctx, x.ws, x.opt.Dir, x.D.Blobs[bi])
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	x.cache[bi] = data
	x.order = append(x.order, bi)
	if len(x.order) > 32 {
		delete(x.cache, x.order[0])
		x.order = x.order[1:]
	}
	x.mu.Unlock()
	return data, nil
}

// readBlob returns the bytes of a blob of the index, from the blob store or, for
// the code pipeline, from the project folder dir (verified against the hash).
func readBlob(ctx context.Context, ws *knowledge.Workspace, dir string, b Blob) ([]byte, error) {
	if b.Tree {
		return ws.ReadTree(ctx, dir, b.Path, b.Hash)
	}
	return ws.Blobs.Get(ctx, b.Hash)
}

// text reconstructs the text of chunk c byte for byte from its blob and returns
// it with the 1-based line the chunk starts on.
func (x *Index) text(ctx context.Context, c int) (string, int, error) {
	ch := x.D.Chunks[c]
	data, err := x.blobBytes(ctx, ch.Blob)
	if err != nil {
		return "", 0, err
	}
	if int(ch.End) > len(data) {
		return "", 0, fmt.Errorf("retr: chunk %d outside its blob", c)
	}
	line := 1 + strings.Count(string(data[:ch.Start]), "\n")
	return string(data[ch.Start:ch.End]), line, nil
}

// chunkEntities returns the entities mentioned in chunk c.
func (x *Index) chunkEntities(c int) []uint32 { return x.D.ChunkEnt[x.D.ChunkOff[c]:x.D.ChunkOff[c+1]] }

// flatKMax is the longest list the flat search returns (the thorough budget).
const flatKMax = 512
