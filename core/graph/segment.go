package graph

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"unsafe"

	"github.com/siherrmann/miner/model"
)

// The co-occurrence segment is a symmetric CSR graph in one object of the blob store
// (content addressed: the same for a local folder and an object store); the catalog keeps just the pointer to it (plan section 7, decision 1).
// Every undirected edge is stored in both directions. Nodes are the entity keys
// in bytewise order, so a key is found by binary search and a node index is
// stable for the life of one segment.
//
//	header   96 bytes: magic, n, m, keyBytes, then the offsets of the sections
//	offs     u64[n+1]   row starts into nbr/cnt/nbl
//	nbr      u32[m]     neighbour node
//	cnt      u32[m]     windows in which the pair occurs together
//	nbl      u32[m]     blobs in which the pair occurs together
//	nwin     u32[n]     windows containing the entity
//	nblob    u32[n]     blobs containing the entity
//	keyoff   u64[n+1]   starts into the key bytes
//	keys     bytes
//
// Sections are 8-byte aligned. Integers are little endian (the bytes are read by
// reinterpreting them, which is only valid on little-endian hosts;
// ParseSegment checks).
const segMagic = "KBCSR001"

// hdrSize is the size of the segment header.
const hdrSize = 96

// maxSegNodes bounds the nodes of a segment: a node index is a uint32 in the
// file and an int32 in the weighted graph Louvain runs on.
const maxSegNodes = math.MaxInt32

// checkNodes refuses a node count beyond maxSegNodes, so a project with more
// entities fails with an error instead of wrapping its node indexes.
func checkNodes(n uint64) error {
	if n > maxSegNodes {
		return fmt.Errorf("graph: %d segment nodes exceed %d: %w", n, maxSegNodes, model.ErrInvalid)
	}
	return nil
}

// node is one row of the node table written into a segment.
type node struct {
	Key     string
	Windows uint32
	Blobs   uint32
}

// edge is one undirected pair of node indexes with its counts.
type edge struct {
	A, B  uint32
	Cnt   uint32
	Blobs uint32
}

// align8 rounds n up to a multiple of 8.
func align8(n uint64) uint64 { return (n + 7) &^ 7 }

// littleEndian reports whether the host stores integers little endian.
func littleEndian() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1 // #nosec G103 -- reads the first byte of a local uint16, inside its 2 bytes
}

// encodeSegment encodes nodes (sorted by key) and edges (any order, A != B).
// Edges with a zero count are dropped.
func encodeSegment(nodes []node, edges []edge) ([]byte, error) {
	if !sort.SliceIsSorted(nodes, func(i, j int) bool { return nodes[i].Key < nodes[j].Key }) {
		return nil, fmt.Errorf("graph: segment nodes must be sorted by key")
	}
	if err := checkNodes(uint64(len(nodes))); err != nil {
		return nil, err
	}
	n := len(nodes)
	deg := make([]uint64, n+1)
	kept := make([]edge, 0, len(edges))
	for _, e := range edges {
		if e.Cnt == 0 || e.A == e.B {
			continue
		}
		if e.A > e.B {
			e.A, e.B = e.B, e.A
		}
		kept = append(kept, e)
		deg[e.A+1]++
		deg[e.B+1]++
	}
	for i := 0; i < n; i++ {
		deg[i+1] += deg[i]
	}
	m := deg[n]
	nbr := make([]uint32, m)
	cnt := make([]uint32, m)
	nbl := make([]uint32, m)
	pos := append([]uint64(nil), deg[:n]...)
	for _, e := range kept {
		p := pos[e.A]
		pos[e.A]++
		nbr[p], cnt[p], nbl[p] = e.B, e.Cnt, e.Blobs
		p = pos[e.B]
		pos[e.B]++
		nbr[p], cnt[p], nbl[p] = e.A, e.Cnt, e.Blobs
	}
	for i := 0; i < n; i++ {
		lo, hi := deg[i], deg[i+1]
		if hi-lo > 1 {
			sort.Sort(&rowSorter{nbr[lo:hi], cnt[lo:hi], nbl[lo:hi]})
		}
	}
	keyoff := make([]uint64, n+1)
	for i, nd := range nodes {
		keyoff[i+1] = keyoff[i] + uint64(len(nd.Key))
	}
	offOffs := uint64(hdrSize)
	offNbr := align8(offOffs + 8*uint64(n+1))
	offCnt := align8(offNbr + 4*m)
	offNbl := align8(offCnt + 4*m)
	offNwin := align8(offNbl + 4*m)
	offNblob := align8(offNwin + 4*uint64(n))
	offKeyoff := align8(offNblob + 4*uint64(n))
	offKeys := align8(offKeyoff + 8*uint64(n+1))
	total := offKeys + keyoff[n]

	out := make([]byte, 0, total)
	var written uint64
	put := func(b []byte) {
		out = append(out, b...)
		written += uint64(len(b))
	}
	padTo := func(off uint64) {
		if off > written {
			put(make([]byte, off-written))
		}
	}
	hdr := make([]byte, hdrSize)
	copy(hdr, segMagic)
	for i, v := range []uint64{uint64(n), m, keyoff[n], offOffs, offNbr, offCnt, offNbl, offNwin, offNblob, offKeyoff, offKeys} {
		binary.LittleEndian.PutUint64(hdr[8+8*i:], v)
	}
	put(hdr)
	u64 := func(s []uint64) {
		b := make([]byte, 8*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint64(b[8*i:], v)
		}
		put(b)
	}
	u32 := func(s []uint32) {
		b := make([]byte, 4*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint32(b[4*i:], v)
		}
		put(b)
	}
	padTo(offOffs)
	u64(deg)
	padTo(offNbr)
	u32(nbr)
	padTo(offCnt)
	u32(cnt)
	padTo(offNbl)
	u32(nbl)
	padTo(offNwin)
	nw := make([]uint32, n)
	nb := make([]uint32, n)
	for i, nd := range nodes {
		nw[i], nb[i] = nd.Windows, nd.Blobs
	}
	u32(nw)
	padTo(offNblob)
	u32(nb)
	padTo(offKeyoff)
	u64(keyoff)
	padTo(offKeys)
	for _, nd := range nodes {
		put([]byte(nd.Key))
	}
	padTo(total)
	return out, nil
}

// rowSorter sorts the three parallel slices of one row by neighbour.
type rowSorter struct{ nbr, cnt, nbl []uint32 }

// Len implements sort.Interface.
func (r *rowSorter) Len() int { return len(r.nbr) }

// Less implements sort.Interface.
func (r *rowSorter) Less(i, j int) bool { return r.nbr[i] < r.nbr[j] }

// Swap implements sort.Interface.
func (r *rowSorter) Swap(i, j int) {
	r.nbr[i], r.nbr[j] = r.nbr[j], r.nbr[i]
	r.cnt[i], r.cnt[j] = r.cnt[j], r.cnt[i]
	r.nbl[i], r.nbl[j] = r.nbl[j], r.nbl[i]
}

// Segment is an opened co-occurrence segment (the bytes of one object).
type Segment struct {
	data []byte

	n, m                     uint64
	offs                     []uint64
	nbr, cnt, nbl, nwin, nbk []uint32
	keyoff                   []uint64
	keys                     []byte
}

// u64s views count uint64 values of b at off in place.
func u64s(b []byte, off, count uint64) []uint64 {
	if count == 0 {
		return nil
	}
	return unsafe.Slice((*uint64)(unsafe.Pointer(&b[off])), int(count)) // #nosec G103 G115 -- parseSegment checked off 8-aligned on 8-aligned bytes and off+8*count <= len(b), so count fits int
}

// u32s views count uint32 values of b at off in place.
func u32s(b []byte, off, count uint64) []uint32 {
	if count == 0 {
		return nil
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&b[off])), int(count)) // #nosec G103 G115 -- parseSegment checked off 4-aligned on 8-aligned bytes and off+4*count <= len(b), so count fits int
}

// parseSegment reads an encoded segment. The bytes are used in place and must
// not change while the segment is in use. The segment is an object of the blob
// store, so it is checked before use: every section lies inside the bytes, the
// row and key offsets run from 0 to their section's end without going back, every
// neighbour is a node, and the keys are strictly sorted (Lookup searches them).
func parseSegment(data []byte) (*Segment, error) {
	if !littleEndian() {
		return nil, fmt.Errorf("graph: segments need a little-endian host")
	}
	if len(data) > 0 && uintptr(unsafe.Pointer(&data[0]))%8 != 0 { // #nosec G103 -- only the address is read, to check the alignment of the typed views
		// the typed views need 8-byte alignment
		data = append(make([]byte, 0, len(data)+8), data...)
		if uintptr(unsafe.Pointer(&data[0]))%8 != 0 { // #nosec G103 -- only the address is read, to check the alignment of the typed views
			return nil, fmt.Errorf("graph: cannot align the segment bytes")
		}
	}
	if len(data) < hdrSize || string(data[:8]) != segMagic {
		return nil, fmt.Errorf("graph: not a co-occurrence segment")
	}
	h := func(i int) uint64 { return binary.LittleEndian.Uint64(data[8+8*i:]) }
	n, m, kb := h(0), h(1), h(2)
	size := uint64(len(data))
	// n, m and kb are bounded by the size before they are multiplied: no product overflows
	if n >= size/8 || m > size/4 || kb > size {
		return nil, fmt.Errorf("graph: segment counts exceed its %d bytes", size)
	}
	if err := checkNodes(n); err != nil {
		return nil, err
	}
	sections := []struct{ off, bytes, align uint64 }{
		{h(3), 8 * (n + 1), 8}, {h(4), 4 * m, 4}, {h(5), 4 * m, 4}, {h(6), 4 * m, 4},
		{h(7), 4 * n, 4}, {h(8), 4 * n, 4}, {h(9), 8 * (n + 1), 8}, {h(10), kb, 1},
	}
	for _, sec := range sections {
		if sec.off < hdrSize || sec.off%sec.align != 0 || sec.off > size || sec.bytes > size-sec.off {
			return nil, fmt.Errorf("graph: segment is truncated")
		}
	}
	s := &Segment{data: data, n: n, m: m}
	s.offs = u64s(data, h(3), n+1)
	s.nbr = u32s(data, h(4), m)
	s.cnt = u32s(data, h(5), m)
	s.nbl = u32s(data, h(6), m)
	s.nwin = u32s(data, h(7), n)
	s.nbk = u32s(data, h(8), n)
	s.keyoff = u64s(data, h(9), n+1)
	s.keys = data[h(10) : h(10)+kb]
	if !monotone(s.offs, m) || !monotone(s.keyoff, kb) {
		return nil, fmt.Errorf("graph: segment offsets are corrupt")
	}
	for _, j := range s.nbr {
		if uint64(j) >= n {
			return nil, fmt.Errorf("graph: segment edge to node %d of %d", j, n)
		}
	}
	for i := 1; i < s.N(); i++ {
		if s.Key(i-1) >= s.Key(i) {
			return nil, fmt.Errorf("graph: segment keys are not sorted")
		}
	}
	return s, nil
}

// monotone reports whether the offsets start at 0, never go back and end at end.
func monotone(offs []uint64, end uint64) bool {
	if len(offs) == 0 || offs[0] != 0 || offs[len(offs)-1] != end {
		return false
	}
	for i := 1; i < len(offs); i++ {
		if offs[i] < offs[i-1] {
			return false
		}
	}
	return true
}

// close releases the bytes of the segment. It cannot fail: the bytes are a
// slice the garbage collector frees, not a mapping or a file.
func (s *Segment) close() {
	if s != nil {
		s.data = nil
	}
}

// N is the number of nodes.
func (s *Segment) N() int { return int(s.n) } // #nosec G115 -- parseSegment checked n <= maxSegNodes

// bytes is the file size.
func (s *Segment) bytes() int { return len(s.data) }

// Key returns the entity key of node i.
func (s *Segment) Key(i int) string { return string(s.keys[s.keyoff[i]:s.keyoff[i+1]]) }

// windows is the number of windows containing node i.
func (s *Segment) windows(i int) int { return int(s.nwin[i]) }

// Row returns the neighbours of node i with the pair counts (slices into the
// mapping: valid until Close, read only).
func (s *Segment) Row(i int) (nbr, cnt, blobs []uint32) {
	lo, hi := s.offs[i], s.offs[i+1]
	return s.nbr[lo:hi], s.cnt[lo:hi], s.nbl[lo:hi]
}

// Lookup returns the node index of key.
func (s *Segment) Lookup(key string) (int, bool) {
	i := sort.Search(s.N(), func(i int) bool { return s.Key(i) >= key })
	if i < s.N() && s.Key(i) == key {
		return i, true
	}
	return 0, false
}
