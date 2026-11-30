package retr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// MetaKey is the facet of the scope that points at the index object.
const MetaKey = "retr"

// meta is the facet.
type meta struct {
	Obj     string `json:"obj"`
	Version string `json:"v"`
	// Embedder is the signature of the vectors in the index ("" = none yet: BM25 only).
	Embedder string `json:"emb"`
	Chunks   int    `json:"chunks"`
	Vectors  int    `json:"vecs"`
	Open     int    `json:"open,omitempty"`
	Bytes    int    `json:"bytes"`
	// Inputs identifies what the index was built from (blobs, paths, set versions,
	// aliases, the vectors handed in): the same inputs need no new build.
	Inputs string `json:"in,omitempty"`
}

// BuildOptions of Build.
type BuildOptions struct {
	// Dir is the folder of the project store the catalog paths are relative to
	// (a store path, "" = the project root); blobs of files that live only there
	// (store=tree, the code pipeline) are read from it and verified against
	// their hash.
	Dir string
	// Blobs are the documents of the folders at level embed (blob hash -> true);
	// only they are indexed. Required.
	Blobs map[string]bool
}

// BuildReport is what Build did.
type BuildReport struct {
	Blobs, Chunks, Vectors, Open      int
	Terms, Entities, XNodes, XEdges   int
	Unresolved                        int
	XByType                           map[string]int // exact edges by type
	ReadDur, LexDur, VecDur, TotalDur time.Duration
	Bytes                             int
}

// blobRef is a document of the index before it is read: its blob, its first path and
// whether its bytes live in the working tree only.
type blobRef struct {
	hash, path string
	tree       bool
}

// Build derives the retrieval index from the mention sets of the live blobs and
// stores it as one object. The vectors are the ones handed in from outside
// (core/feed): a chunk without one is not in the vector channel (it is still
// found by BM25) and is counted in the report as open. The miner computes no
// vector.
func Build(ctx context.Context, ws *knowledge.Workspace, o BuildOptions) (BuildReport, error) {
	t0 := time.Now()
	var rep BuildReport
	if len(o.Blobs) == 0 {
		return rep, fmt.Errorf("retr: no document is at level embed")
	}
	vinfo, haveVec, err := feed.GetVector(ctx, ws)
	if err != nil {
		return rep, err
	}
	var entries []catalog.Entry
	var aliases map[string]string
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		if entries, err = tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile}); err != nil {
			return err
		}
		aliases, err = catalog.ScanAliases(tx, ws.RootID)
		return err
	}); err != nil {
		return rep, err
	}
	al := ents.Aliases(aliases)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	seen := map[string]bool{}
	var blobs []blobRef
	for _, e := range entries {
		if e.Blob == "" || seen[e.Blob] || !o.Blobs[e.Blob] || (e.PipelineEff != catalog.PipelineKnowledge && e.PipelineEff != catalog.PipelineCode) {
			continue
		}
		seen[e.Blob] = true
		blobs = append(blobs, blobRef{e.Blob, e.Path, e.Attrs["store"] == "tree"})
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].path < blobs[j].path })

	d := &Data{Version: dataVersion, Embedder: vinfo.Sig, Dim: vinfo.Dim}
	vecOf := map[string]uint32{}
	entMap := map[string][]uint32{} // entity key -> chunks
	chunkEnts := [][]string{}       // chunk -> entity keys
	termIdx := map[string]map[uint32]uint16{}
	var docLen []uint16

	type fileInfo struct {
		dir    string
		set    catalog.MentionSet
		blob   uint32
		chunks [2]int // first chunk, end chunk (exclusive)
	}
	var files []fileInfo

	tr := time.Now()
	for _, b := range blobs {
		var ms catalog.MentionSet
		if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			var err error
			ms, err = catalog.GetMentions(tx, ws.RootID, b.hash)
			return err
		}); err != nil {
			continue // no entity pipeline ran for this blob (e.g. a format without a parser)
		}
		// the folder first when its file is still the blob (hot after the scan), else
		// the store; verified against the hash either way
		data, err := ws.ReadTree(ctx, o.Dir, b.path, b.hash)
		if err != nil && !b.tree {
			data, err = ws.Blobs.Get(ctx, b.hash)
		}
		if err != nil {
			return rep, fmt.Errorf("retr: %s: %w", b.path, err)
		}
		if _, err := toU32(len(data), "bytes of a blob"); err != nil {
			return rep, fmt.Errorf("retr: %s: %w", b.path, err)
		}
		bidx, err := toU32(len(d.Blobs), "blobs")
		if err != nil {
			return rep, err
		}
		d.Blobs = append(d.Blobs, Blob{Hash: b.hash, Path: b.path, Test: feed.IsTestFile(b.path), Tree: b.tree})
		refs := ms.Chunks
		if len(refs) == 0 {
			refs = ms.Atoms
		}
		fi := fileInfo{dir: path.Dir(b.path), set: ms, blob: bidx}
		fi.chunks[0] = len(d.Chunks)
		ments := ms.Mentions // sorted by Start
		for _, r := range refs {
			if r.Start < 0 || r.End > len(data) || r.Start >= r.End {
				return rep, fmt.Errorf("retr: %s: chunk [%d,%d) outside the blob", b.path, r.Start, r.End)
			}
			text := string(data[r.Start:r.End])
			ci, err := toU32(len(d.Chunks), "chunks")
			if err != nil {
				return rep, err
			}
			vi, ok := vecOf[r.Hash]
			if !ok {
				vi = uint32(len(d.VecHash)) // #nosec G115 -- every vector comes with a chunk: len(d.VecHash) <= len(d.Chunks) = ci, checked above
				vecOf[r.Hash] = vi
				d.VecHash = append(d.VecHash, r.Hash)
			}
			start, end := uint32(r.Start), uint32(r.End) // #nosec G115 -- 0 <= Start < End <= len(data), which toU32 checked above
			d.Chunks = append(d.Chunks, Chunk{Blob: bidx, Start: start, End: end, Vec: vi})
			// entities: the mentions that start inside the chunk
			lo := sort.Search(len(ments), func(i int) bool { return ments[i].Start >= r.Start })
			var keys []string
			seenKey := map[string]bool{}
			for i := lo; i < len(ments) && ments[i].Start < r.End; i++ {
				k := al.Canon(ments[i].Key)
				if !seenKey[k] {
					seenKey[k] = true
					keys = append(keys, k)
				}
			}
			chunkEnts = append(chunkEnts, keys)
			// lexical
			tf := map[string]uint16{}
			n := 0
			for _, t := range Tokens(text) {
				if tf[t] < 65535 {
					tf[t]++
				}
				n++
			}
			for t, c := range tf {
				m := termIdx[t]
				if m == nil {
					m = map[uint32]uint16{}
					termIdx[t] = m
				}
				m[ci] = c
			}
			docLen = append(docLen, uint16(min(n, 65535)))
		}
		fi.chunks[1] = len(d.Chunks)
		files = append(files, fi)
	}
	rep.ReadDur = time.Since(tr)
	rep.Blobs, rep.Chunks = len(d.Blobs), len(d.Chunks)

	// --- exact channel
	nodeIdx := map[string]uint32{}
	addNode := func(key, name, kind string, test bool) (uint32, error) {
		if i, ok := nodeIdx[key]; ok {
			return i, nil
		}
		i, err := toU32(len(d.XNodes), "exact nodes")
		if err != nil {
			return 0, err
		}
		d.XNodes = append(d.XNodes, XNode{Key: key, Name: name, Kind: kind, Test: test})
		nodeIdx[key] = i
		return i, nil
	}
	chunksIn := func(f fileInfo, s, e, limit int) []uint32 {
		cs := d.Chunks[f.chunks[0]:f.chunks[1]]
		lo := sort.Search(len(cs), func(i int) bool { return int(cs[i].End) > s })
		var out []uint32
		for i := lo; i < len(cs) && int(cs[i].Start) < e; i++ {
			out = append(out, uint32(f.chunks[0]+i)) // #nosec G115 -- a chunk index below len(d.Chunks), whose every index passed toU32
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return out
	}
	type symDef struct {
		node uint32
		dir  string
		name string
	}
	byBare := map[string][]symDef{}
	var pending2 []struct {
		f fileInfo
		e catalog.Edge
	}
	type entAssign struct {
		key    string
		chunks []uint32
	}
	var assigns []entAssign
	for _, f := range files {
		blobRow := d.Blobs[f.blob]
		for _, e := range f.set.Edges {
			switch e.Typ {
			case catalog.EdgeContains:
				continue // second pass
			case catalog.EdgeDefines:
				name := e.Dst
				key := "fn:" + f.dir + "|" + name
				kind := e.Qual
				if strings.Contains(name, ".") && kind == "func" {
					kind = "method"
				}
				ni, err := addNode(key, name, kind, blobRow.Test)
				if err != nil {
					return rep, err
				}
				d.XNodes[ni].Chunks = append(d.XNodes[ni].Chunks, chunksIn(f, e.Start, e.End, 3)...)
				bare := name[strings.LastIndex(name, ".")+1:]
				byBare[bare] = append(byBare[bare], symDef{ni, f.dir, name})
				pk, err := addNode("pkg:"+f.dir, f.dir, "pkg", false)
				if err != nil {
					return rep, err
				}
				d.XEdges = append(d.XEdges, XEdge{A: pk, B: ni, Typ: xDefines})
			case catalog.EdgeCalls, catalog.EdgeImports:
				pending2 = append(pending2, struct {
					f fileInfo
					e catalog.Edge
				}{f, e})
			}
		}
		for _, e := range f.set.Edges {
			if e.Typ != catalog.EdgeContains {
				continue
			}
			key := al.Canon(e.Dst)
			class, rest := ents.SplitKey(key)
			ni, err := addNode(key, rest, class, blobRow.Test)
			if err != nil {
				return rep, err
			}
			const limit = 12
			cs := chunksIn(f, e.Start, e.End, limit+1)
			if len(cs) > limit {
				cs = nil // a large section is not an atom-level thing; its members are
			}
			d.XNodes[ni].Chunks = append(d.XNodes[ni].Chunks, cs...)
			if len(cs) > 0 {
				assigns = append(assigns, entAssign{key, cs})
			}
			if e.Src != "" {
				si, err := addNode(al.Canon(e.Src), "", "", blobRow.Test)
				if err != nil {
					return rep, err
				}
				d.XEdges = append(d.XEdges, XEdge{A: si, B: ni, Typ: xContains})
			}
		}
	}
	// calls and imports need every declaration: resolve now
	// An import path and a directory of the workspace name the same package when
	// their last elements agree; of several directories the one that shares the
	// most trailing elements with the path wins ("x/gpuer/platform/rocm" is
	// gpuer/platform/rocm, not another folder called rocm).
	allDirs := map[string]bool{}
	for k := range nodeIdx {
		if strings.HasPrefix(k, "pkg:") {
			allDirs[strings.TrimPrefix(k, "pkg:")] = true
		}
	}
	bestDir := map[string]string{} // import path -> the one directory it names ("" = none or ambiguous)
	dirFor := func(imp string) string {
		if d, ok := bestDir[imp]; ok {
			return d
		}
		best, bs, tie := "", 0, false
		for dir := range allDirs {
			s := suffixScore(dir, imp)
			switch {
			case s > bs:
				best, bs, tie = dir, s, false
			case s == bs && s > 0:
				tie = true
			}
		}
		if tie {
			best = ""
		}
		bestDir[imp] = best
		return best
	}
	pkgMatch := func(dir, imp string) bool { return dir != "" && dirFor(imp) == dir }
	fileImports := map[string]map[string]string{} // dir|blob -> alias -> path
	for _, p := range pending2 {
		if p.e.Typ != catalog.EdgeImports {
			continue
		}
		k := fmt.Sprint(p.f.blob)
		if fileImports[k] == nil {
			fileImports[k] = map[string]string{}
		}
		alias := p.e.Qual
		if alias == "" {
			alias = path.Base(p.e.Dst)
		}
		fileImports[k][alias] = p.e.Dst
		// package -> package (resolved against the directories that hold declarations)
		if from, ok := nodeIdx["pkg:"+p.f.dir]; ok {
			if to, found := nodeIdx["pkg:"+dirFor(p.e.Dst)]; found && dirFor(p.e.Dst) != "" && dirFor(p.e.Dst) != p.f.dir {
				d.XEdges = append(d.XEdges, XEdge{A: from, B: to, Typ: xImports})
			} else {
				d.Unresolved++
			}
		}
	}
	for _, p := range pending2 {
		if p.e.Typ != catalog.EdgeCalls {
			continue
		}
		src, ok := nodeIdx["fn:"+p.f.dir+"|"+p.e.Src]
		if !ok {
			continue
		}
		var cands []symDef
		for _, c := range byBare[p.e.Dst] {
			switch {
			case p.e.Qual == "":
				if c.dir == p.f.dir {
					cands = append(cands, c)
				}
			default:
				if ip, isPkg := fileImports[fmt.Sprint(p.f.blob)][p.e.Qual]; isPkg {
					if pkgMatch(c.dir, ip) {
						cands = append(cands, c)
					}
				} else if strings.Contains(c.name, ".") { // a method called on a value
					cands = append(cands, c)
				}
			}
		}
		if len(cands) != 1 || cands[0].node == src {
			d.Unresolved++
			continue
		}
		d.XEdges = append(d.XEdges, XEdge{A: src, B: cands[0].node, Typ: xCalls})
	}
	sort.SliceStable(d.XEdges, func(i, j int) bool {
		a, b := d.XEdges[i], d.XEdges[j]
		if a.Typ != b.Typ {
			return a.Typ < b.Typ
		}
		if a.A != b.A {
			return a.A < b.A
		}
		return a.B < b.B
	})
	out := d.XEdges[:0]
	for i, e := range d.XEdges {
		if i == 0 || e.A != d.XEdges[i-1].A || e.B != d.XEdges[i-1].B || e.Typ != d.XEdges[i-1].Typ {
			out = append(out, e)
		}
	}
	d.XEdges = out
	for _, a := range assigns { // a unit's entity key belongs to the chunks that hold it
		for _, c := range a.chunks {
			chunkEnts[c] = appendUnique(chunkEnts[c], a.key)
		}
	}
	rep.XNodes, rep.XEdges, rep.Unresolved = len(d.XNodes), len(d.XEdges), d.Unresolved
	rep.XByType = map[string]int{}
	for _, e := range d.XEdges {
		rep.XByType[xTypeName(e.Typ)]++
	}

	// --- postings
	tl := time.Now()
	d.Terms = make([]string, 0, len(termIdx))
	for t := range termIdx {
		d.Terms = append(d.Terms, t)
	}
	sort.Strings(d.Terms)
	d.PostOff = make([]uint32, 0, len(d.Terms)+1)
	d.PostOff = append(d.PostOff, 0)
	for _, t := range d.Terms {
		m := termIdx[t]
		cs := make([]uint32, 0, len(m))
		for c := range m {
			cs = append(cs, c)
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i] < cs[j] })
		for _, c := range cs {
			d.PostChunk = append(d.PostChunk, c)
			d.PostTF = append(d.PostTF, m[c])
		}
		off, err := toU32(len(d.PostChunk), "postings")
		if err != nil {
			return rep, err
		}
		d.PostOff = append(d.PostOff, off)
	}
	d.DocLen = docLen
	// entity postings
	for ci, keys := range chunkEnts {
		for _, k := range keys {
			entMap[k] = append(entMap[k], uint32(ci))
		}
	}
	d.EntKeys = make([]string, 0, len(entMap))
	for k := range entMap {
		d.EntKeys = append(d.EntKeys, k)
	}
	sort.Strings(d.EntKeys)
	entIdx := make(map[string]uint32, len(d.EntKeys))
	d.EntOff = append(d.EntOff, 0)
	for i, k := range d.EntKeys {
		entIdx[k] = uint32(i)
		cs := entMap[k]
		sort.Slice(cs, func(a, b int) bool { return cs[a] < cs[b] })
		d.EntChunk = append(d.EntChunk, cs...)
		off, err := toU32(len(d.EntChunk), "entity postings")
		if err != nil {
			return rep, err
		}
		d.EntOff = append(d.EntOff, off)
	}
	d.ChunkOff = append(d.ChunkOff, 0)
	for _, keys := range chunkEnts {
		sort.Strings(keys)
		for _, k := range keys {
			d.ChunkEnt = append(d.ChunkEnt, entIdx[k])
		}
		off, err := toU32(len(d.ChunkEnt), "chunk entities")
		if err != nil {
			return rep, err
		}
		d.ChunkOff = append(d.ChunkOff, off)
	}
	rep.Terms, rep.Entities = len(d.Terms), len(d.EntKeys)
	rep.LexDur = time.Since(tl)

	// --- vectors: the ones handed in (feed), by text hash
	te := time.Now()
	if haveVec {
		d.Vec = make([]byte, len(d.VecHash)*d.Dim*2)
		have, err := feed.ReadVectors(ctx, ws, d.VecHash, d.Vec)
		if err != nil {
			return rep, fmt.Errorf("retr: vectors: %w", err)
		}
		for i, ok := range have {
			if !ok {
				d.Missing = append(d.Missing, uint32(i))
			}
		}
	} else {
		d.Missing = make([]uint32, len(d.VecHash))
		for i := range d.Missing {
			d.Missing[i] = uint32(i)
		}
	}
	rep.Vectors, rep.Open = len(d.VecHash)-len(d.Missing), len(d.Missing)
	if haveVec { // vectors of atoms that left the index are dropped with them
		keep := make(map[string]bool, len(d.VecHash))
		for _, h := range d.VecHash {
			keep[h] = true
		}
		if _, err := feed.DeleteVector(ctx, ws, keep); err != nil {
			return rep, err
		}
	}
	rep.VecDur = time.Since(te)

	// the inputs are identified after the vectors of atoms that left were dropped: the next run compares with what is stored now
	vinfo, _, err = feed.GetVector(ctx, ws)
	if err != nil {
		return rep, err
	}
	inputs, err := inputsSig(ctx, ws, vinfo, o.Blobs)
	if err != nil {
		return rep, err
	}

	// --- store
	raw, err := d.encode()
	if err != nil {
		return rep, err
	}
	obj, err := ws.Blobs.Put(ctx, raw)
	if err != nil {
		return rep, err
	}
	rep.Bytes = len(raw)
	var old meta
	oldOK := false
	if m, ok := loadMeta(ctx, ws); ok {
		old, oldOK = m, true
	}
	meta, _ := json.Marshal(meta{Obj: obj, Version: dataVersion, Embedder: d.Embedder, Chunks: len(d.Chunks), Vectors: rep.Vectors, Open: rep.Open, Bytes: len(raw), Inputs: inputs})
	if err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		return catalog.PutMeta(tx, ws.RootID, MetaKey, string(meta))
	}); err != nil {
		return rep, err
	}
	if oldOK && old.Obj != obj {
		_ = ws.Blobs.Delete(ctx, old.Obj)
	}
	rep.TotalDur = time.Since(t0)
	return rep, nil
}

// toU32 converts a count or an offset of the index to the uint32 the index
// stores, so a project that outgrows it fails with an error instead of wrapping.
func toU32(v int, what string) (uint32, error) {
	if v < 0 || v > math.MaxUint32 {
		return 0, fmt.Errorf("retr: %d %s do not fit in 32 bits: %w", v, what, model.ErrInvalid)
	}
	return uint32(v), nil
}

// appendUnique appends k to s unless s holds it already.
func appendUnique(s []string, k string) []string {
	for _, x := range s {
		if x == k {
			return s
		}
	}
	return append(s, k)
}

// loadMeta reads the facet that points at the index object (ok false: no index, or a
// facet that does not parse).
func loadMeta(ctx context.Context, ws *knowledge.Workspace) (meta, bool) {
	var m meta
	ok := false
	_ = ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		v, err := catalog.GetMeta(tx, ws.RootID, MetaKey)
		if err == nil && v != "" && json.Unmarshal([]byte(v), &m) == nil {
			ok = true
		}
		return nil
	})
	return m, ok
}

// Drop removes the index object and its facet.
func Drop(ctx context.Context, ws *knowledge.Workspace) {
	if m, ok := loadMeta(ctx, ws); ok {
		_ = ws.Blobs.Delete(ctx, m.Obj)
	}
	_ = ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return tx.DeleteRow(ws.RootID, catalog.TableMeta, MetaKey) })
}

// suffixScore counts the trailing path elements two paths share (0 when their
// last elements differ).
func suffixScore(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	n := 0
	for i, j := len(as)-1, len(bs)-1; i >= 0 && j >= 0 && as[i] == bs[j]; i, j = i-1, j-1 {
		n++
	}
	return n
}

// inputsSig identifies everything the index is built from: the vectors handed in (signature, dimension, generation), the
// paths and blobs of the documents at level embed with the versions of their
// mention sets (the level and the model are part of those), and the alias table.
func inputsSig(ctx context.Context, ws *knowledge.Workspace, vec model.VectorInfo, include map[string]bool) (string, error) {
	vers, err := graph.SetVersions(ctx, ws)
	if err != nil {
		return "", err
	}
	var lines []string
	var aliases map[string]string
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		es, err := tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
		for _, e := range es {
			if include[e.Blob] && (e.PipelineEff == catalog.PipelineKnowledge || e.PipelineEff == catalog.PipelineCode) {
				lines = append(lines, e.Path+"\x00"+e.Blob+"\x00"+vers[e.Blob]+"\x00"+e.Attrs["store"])
			}
		}
		if err != nil {
			return err
		}
		aliases, err = catalog.ScanAliases(tx, ws.RootID)
		return err
	}); err != nil {
		return "", err
	}
	sort.Strings(lines)
	for k, v := range aliases {
		lines = append(lines, "~"+k+"\x00"+v)
	}
	sort.Strings(lines)
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00", dataVersion, vec.Sig, vec.Dim, vec.Sum)
	for _, l := range lines {
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

// Current reports whether the stored index was built from exactly the inputs
// the documents at level embed have now (nothing to do).
func Current(ctx context.Context, ws *knowledge.Workspace, include map[string]bool) (bool, error) {
	m, ok := loadMeta(ctx, ws)
	if !ok || m.Inputs == "" || len(include) == 0 {
		return false, nil
	}
	vec, _, err := feed.GetVector(ctx, ws)
	if err != nil {
		return false, err
	}
	sig, err := inputsSig(ctx, ws, vec, include)
	return err == nil && sig == m.Inputs, err
}

// Exists reports whether an index is stored.
func Exists(ctx context.Context, ws *knowledge.Workspace) bool {
	_, ok := loadMeta(ctx, ws)
	return ok
}
