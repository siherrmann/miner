package seal

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
)

// Leaf is one file of a sealed subtree: its name relative to the sealed
// folder and the hash of its bytes.
type Leaf struct {
	Name string
	Blob string
}

// ManifestName is the text file written into a sealed folder (local mode).
// It is a convenience for offline checking, never the source of truth.
const ManifestName = ".seal"

// leafHash hashes one leaf with a 0 prefix; nodes carry a 1 prefix, so a leaf
// can never be passed off as an inner node.
func leafHash(l Leaf) [32]byte {
	return sha256.Sum256([]byte("\x00" + l.Name + "\x00" + l.Blob))
}

// merkleRoot is the root hash over (name, blob) pairs, independent of the
// order the leaves are given in: leaves are sorted by name, hashed with a
// leaf prefix, and combined pairwise with a node prefix (an odd last node is
// promoted unchanged). An empty set has the root of the empty string.
func merkleRoot(leaves []Leaf) string {
	if len(leaves) == 0 {
		h := sha256.Sum256(nil)
		return hex.EncodeToString(h[:])
	}
	ls := append([]Leaf(nil), leaves...)
	sort.Slice(ls, func(i, j int) bool { return ls[i].Name < ls[j].Name })
	level := make([][32]byte, len(ls))
	for i, l := range ls {
		level[i] = leafHash(l)
	}
	for len(level) > 1 {
		next := make([][32]byte, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			if i+1 == len(level) {
				next = append(next, level[i])
				continue
			}
			buf := make([]byte, 0, 65)
			buf = append(buf, 1)
			buf = append(buf, level[i][:]...)
			buf = append(buf, level[i+1][:]...)
			next = append(next, sha256.Sum256(buf))
		}
		level = next
	}
	return hex.EncodeToString(level[0][:])
}
