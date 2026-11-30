package seal

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func hx(c string) string { return strings.Repeat(c, 64) }

func TestLeafHash(t *testing.T) {
	t.Run("name and blob both count", func(t *testing.T) {
		base := leafHash(Leaf{"a", hx("a")})
		assert.NotEqual(t, base, leafHash(Leaf{"b", hx("a")}))
		assert.NotEqual(t, base, leafHash(Leaf{"a", hx("b")}))
	})
	t.Run("the separator keeps name and blob apart", func(t *testing.T) {
		assert.NotEqual(t, leafHash(Leaf{"ab", "c"}), leafHash(Leaf{"a", "bc"}))
	})
	t.Run("is deterministic", func(t *testing.T) {
		assert.Equal(t, leafHash(Leaf{"a", hx("a")}), leafHash(Leaf{"a", hx("a")}))
	})
}

func TestMerkleRoot(t *testing.T) {
	a := Leaf{"a.md", hx("a")}
	b := Leaf{"b.md", hx("b")}
	c := Leaf{"c.md", hx("c")}
	t.Run("order independent", func(t *testing.T) {
		assert.Equal(t, merkleRoot([]Leaf{a, b, c}), merkleRoot([]Leaf{c, a, b}))
	})
	t.Run("name and content both count", func(t *testing.T) {
		base := merkleRoot([]Leaf{a, b})
		assert.NotEqual(t, base, merkleRoot([]Leaf{{"a2.md", a.Blob}, b}), "rename")
		assert.NotEqual(t, base, merkleRoot([]Leaf{{a.Name, hx("z")}, b}), "content")
		assert.NotEqual(t, base, merkleRoot([]Leaf{a}), "removed file")
		assert.NotEqual(t, base, merkleRoot([]Leaf{a, b, c}), "added file")
	})
	t.Run("odd and single and empty", func(t *testing.T) {
		assert.Len(t, merkleRoot([]Leaf{a, b, c}), 64)
		assert.NotEqual(t, merkleRoot([]Leaf{a}), merkleRoot(nil))
		assert.Len(t, merkleRoot(nil), 64)
	})
	t.Run("a leaf cannot be passed off as a node", func(t *testing.T) {
		assert.NotEqual(t, merkleRoot([]Leaf{a, b}), merkleRoot([]Leaf{{"x", merkleRoot([]Leaf{a, b})}}))
	})
	t.Run("does not reorder the caller's slice", func(t *testing.T) {
		ls := []Leaf{c, a}
		merkleRoot(ls)
		assert.Equal(t, []Leaf{c, a}, ls)
	})
}
