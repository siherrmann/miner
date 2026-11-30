package catalog

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRoot is the root the cases write to.
const testRoot = "r1"

// write runs fn in a transaction of c that must succeed.
func write(t *testing.T, c *Catalog, fn func(tx *Tx) error) {
	t.Helper()
	require.NoError(t, c.Tx(t.Context(), fn))
}

// read runs fn in a view of c that must succeed.
func read(t *testing.T, c *Catalog, fn func(tx *Tx) error) {
	t.Helper()
	require.NoError(t, c.View(t.Context(), fn))
}

// newCatalog returns a fresh catalog in a temp dir.
func newCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := Open(t.TempDir(), time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

func TestLevelRank(t *testing.T) {
	t.Run("orders the levels", func(t *testing.T) {
		assert.Equal(t, []int{0, 1, 2}, []int{LevelRank(LevelStruct), LevelRank(LevelEnts), LevelRank(LevelEmbed)})
	})
	t.Run("an unknown level is -1", func(t *testing.T) { assert.Equal(t, -1, LevelRank("x")) })
}

func TestEntryFilter_match(t *testing.T) {
	e := Entry{Kind: KindFile, Blob: "h", SealEff: SealSealed, PipelineEff: PipelineCode}
	t.Run("the empty filter matches", func(t *testing.T) { assert.True(t, EntryFilter{}.match(e)) })
	t.Run("every field set and equal matches", func(t *testing.T) {
		assert.True(t, EntryFilter{Kind: KindFile, Blob: "h", SealEff: SealSealed, PipelineEff: PipelineCode}.match(e))
	})
	t.Run("another kind does not", func(t *testing.T) { assert.False(t, EntryFilter{Kind: KindFolder}.match(e)) })
	t.Run("another seal does not", func(t *testing.T) { assert.False(t, EntryFilter{SealEff: SealOpen}.match(e)) })
	t.Run("another blob does not", func(t *testing.T) { assert.False(t, EntryFilter{Blob: "x"}.match(e)) })
	t.Run("another pipeline does not", func(t *testing.T) {
		assert.False(t, EntryFilter{PipelineEff: PipelineKnowledge}.match(e))
	})
}

func TestBlobFilter_match(t *testing.T) {
	b := BlobRow{Refs: 1, Derived: map[string]string{"outline": "v2"}}
	t.Run("the empty filter matches", func(t *testing.T) { assert.True(t, BlobFilter{}.match(b)) })
	t.Run("a referenced blob is no orphan", func(t *testing.T) { assert.False(t, BlobFilter{Orphans: true}.match(b)) })
	t.Run("a blob without refs is an orphan", func(t *testing.T) {
		assert.True(t, BlobFilter{Orphans: true}.match(BlobRow{}))
	})
	t.Run("a present derived key matches", func(t *testing.T) {
		assert.True(t, BlobFilter{DerivedKey: "outline"}.match(b))
	})
	t.Run("a missing derived key does not", func(t *testing.T) {
		assert.False(t, BlobFilter{DerivedKey: "id"}.match(b))
	})
	t.Run("the derived value must be equal", func(t *testing.T) {
		assert.True(t, BlobFilter{DerivedKey: "outline", DerivedVal: "v2"}.match(b))
		assert.False(t, BlobFilter{DerivedKey: "outline", DerivedVal: "v1"}.match(b))
	})
}

func TestLinkFilter_match(t *testing.T) {
	l := Link{Typ: "cites", SrcBlob: "b", Dst: "d", Resolved: true}
	yes, no := true, false
	t.Run("the empty filter matches", func(t *testing.T) { assert.True(t, LinkFilter{}.match(l)) })
	t.Run("every field set and equal matches", func(t *testing.T) {
		assert.True(t, LinkFilter{Typ: "cites", SrcBlob: "b", Dst: "d", Resolved: &yes}.match(l))
	})
	t.Run("another type does not", func(t *testing.T) { assert.False(t, LinkFilter{Typ: "x"}.match(l)) })
	t.Run("another source does not", func(t *testing.T) { assert.False(t, LinkFilter{SrcBlob: "x"}.match(l)) })
	t.Run("another destination does not", func(t *testing.T) { assert.False(t, LinkFilter{Dst: "x"}.match(l)) })
	t.Run("another resolution does not", func(t *testing.T) { assert.False(t, LinkFilter{Resolved: &no}.match(l)) })
}

func TestEventFilter_match(t *testing.T) {
	e := Event{Seq: 5, Op: "move", Path: "a/f", Dest: "z/f"}
	t.Run("the empty filter matches", func(t *testing.T) { assert.True(t, EventFilter{}.match(e)) })
	t.Run("an earlier event does not", func(t *testing.T) { assert.False(t, EventFilter{FromSeq: 6}.match(e)) })
	t.Run("FromSeq is inclusive", func(t *testing.T) { assert.True(t, EventFilter{FromSeq: 5}.match(e)) })
	t.Run("another op does not", func(t *testing.T) { assert.False(t, EventFilter{Op: "add"}.match(e)) })
	t.Run("the path prefix matches the path", func(t *testing.T) { assert.True(t, EventFilter{PathPrefix: "a/"}.match(e)) })
	t.Run("the path prefix matches the destination", func(t *testing.T) {
		assert.True(t, EventFilter{PathPrefix: "z/"}.match(e))
	})
	t.Run("another folder does not", func(t *testing.T) { assert.False(t, EventFilter{PathPrefix: "b/"}.match(e)) })
}

func TestComputeHash(t *testing.T) {
	a := Event{Root: "r", Seq: 1, TS: 5, Op: "add", Path: "p"}
	t.Run("deterministic", func(t *testing.T) { assert.Equal(t, computeHash(a), computeHash(a)) })
	t.Run("every field matters", func(t *testing.T) {
		for _, mut := range []func(Event) Event{
			func(e Event) Event { e.Root = "x"; return e },
			func(e Event) Event { e.Seq = 2; return e },
			func(e Event) Event { e.TS = 6; return e },
			func(e Event) Event { e.Actor = "x"; return e },
			func(e Event) Event { e.Op = "x"; return e },
			func(e Event) Event { e.Path = "x"; return e },
			func(e Event) Event { e.Dest = "x"; return e },
			func(e Event) Event { e.Blob = "x"; return e },
			func(e Event) Event { e.PrevBlob = "x"; return e },
			func(e Event) Event { e.Payload = "x"; return e },
			func(e Event) Event { e.PrevHash = "x"; return e },
		} {
			assert.NotEqual(t, computeHash(a), computeHash(mut(a)))
		}
	})
	t.Run("the hash itself is not hashed", func(t *testing.T) {
		b := a
		b.Hash = "anything"
		assert.Equal(t, computeHash(a), computeHash(b))
	})
}

func TestChain(t *testing.T) {
	e1 := chain(Event{Root: "r", Op: "a"}, Event{}, 42)
	t.Run("the first event has seq 1 and no predecessor", func(t *testing.T) {
		assert.Equal(t, int64(1), e1.Seq)
		assert.Empty(t, e1.PrevHash)
		assert.Equal(t, computeHash(e1), e1.Hash)
	})
	t.Run("a missing timestamp is now", func(t *testing.T) { assert.Equal(t, int64(42), e1.TS) })
	t.Run("the next event follows the previous", func(t *testing.T) {
		e2 := chain(Event{Root: "r", Op: "b", TS: 7}, e1, 99)
		assert.Equal(t, int64(2), e2.Seq)
		assert.Equal(t, int64(7), e2.TS, "an explicit timestamp is kept")
		assert.Equal(t, e1.Hash, e2.PrevHash)
	})
}

func TestVerifyChain(t *testing.T) {
	e1 := chain(Event{Root: "r", Op: "a"}, Event{}, 1)
	e2 := chain(Event{Root: "r", Op: "b"}, e1, 2)
	e3 := chain(Event{Root: "r", Op: "c"}, e2, 3)
	t.Run("ok", func(t *testing.T) { assert.NoError(t, verifyChain([]Event{e1, e2, e3})) })
	t.Run("empty", func(t *testing.T) { assert.NoError(t, verifyChain(nil)) })
	t.Run("a tail starting later is fine", func(t *testing.T) { assert.NoError(t, verifyChain([]Event{e2, e3})) })
	t.Run("modified", func(t *testing.T) {
		m := e2
		m.Payload = "x"
		assert.ErrorIs(t, verifyChain([]Event{e1, m, e3}), errChain)
	})
	t.Run("removed", func(t *testing.T) { assert.ErrorIs(t, verifyChain([]Event{e1, e3}), errChain) })
	t.Run("reordered", func(t *testing.T) { assert.ErrorIs(t, verifyChain([]Event{e1, e3, e2}), errChain) })
	t.Run("rehashed forgery breaks the next link", func(t *testing.T) {
		m := e2
		m.Payload = "x"
		m.Hash = computeHash(m)
		assert.ErrorIs(t, verifyChain([]Event{e1, m, e3}), errChain)
	})
	t.Run("a first event with a predecessor is broken", func(t *testing.T) {
		m := e1
		m.PrevHash = "x"
		m.Hash = computeHash(m)
		assert.ErrorIs(t, verifyChain([]Event{m}), errChain)
	})
}

func FuzzVerifyChain(f *testing.F) {
	f.Add(int64(2), "x", "", "")
	f.Add(int64(3), "", "p", "h")
	f.Add(int64(2), "", "", "")
	f.Fuzz(func(t *testing.T, seq int64, payload, prevHash, hash string) {
		e1 := chain(Event{Root: "r", Op: "a"}, Event{}, 1)
		e2 := chain(Event{Root: "r", Op: "b"}, e1, 2)
		e3 := chain(Event{Root: "r", Op: "c"}, e2, 3)
		m := e2
		m.Seq, m.Payload, m.PrevHash, m.Hash = seq, payload, prevHash, hash
		if m == e2 {
			assert.NoError(t, verifyChain([]Event{e1, m, e3}))
			return
		}
		assert.ErrorIs(t, verifyChain([]Event{e1, m, e3}), errChain, "any change of a middle event is detected")
	})
}

func TestVerify(t *testing.T) {
	t.Run("an empty journal has nothing to check", func(t *testing.T) {
		n, err := Verify(t.Context(), newCatalog(t), "none")
		require.NoError(t, err)
		assert.Equal(t, 0, n)
	})
	t.Run("counts the events of an unbroken journal", func(t *testing.T) {
		c := newCatalog(t)
		fillEvents(t, c)
		n, err := Verify(t.Context(), c, testRoot)
		require.NoError(t, err)
		assert.Equal(t, 4, n)
	})
	t.Run("a journal without its first event is broken", func(t *testing.T) {
		c := newCatalog(t)
		fillEvents(t, c)
		remove(t, c, testRoot, 1)
		_, err := Verify(t.Context(), c, testRoot)
		assert.ErrorIs(t, err, errChain)
	})
}

func BenchmarkVerify(b *testing.B) {
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	for range 10 {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			for range 1000 {
				if _, err := tx.AppendEvent(Event{Root: "r", Op: "add", Path: "x", Blob: "b"}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	b.ReportAllocs()
	for b.Loop() {
		_, err := Verify(b.Context(), c, "r")
		require.NoError(b, err)
	}
}

func TestParent(t *testing.T) {
	t.Run("a top level name is in the root", func(t *testing.T) { assert.Equal(t, "", Parent("a")) })
	t.Run("drops the last element", func(t *testing.T) {
		assert.Equal(t, "a", Parent("a/b"))
		assert.Equal(t, "a/b", Parent("a/b/c"))
	})
	t.Run("the root has no parent", func(t *testing.T) { assert.Equal(t, "", Parent("")) })
}

func TestBase(t *testing.T) {
	t.Run("is the last element", func(t *testing.T) { assert.Equal(t, "c", Base("a/b/c")) })
	t.Run("a top level name is itself", func(t *testing.T) { assert.Equal(t, "a", Base("a")) })
}

func TestAncestors(t *testing.T) {
	t.Run("a top level name has the root", func(t *testing.T) { assert.Equal(t, []string{""}, Ancestors("a")) })
	t.Run("every folder from the root down", func(t *testing.T) {
		assert.Equal(t, []string{"", "a", "a/b"}, Ancestors("a/b/c"))
	})
	t.Run("the root has none", func(t *testing.T) { assert.Nil(t, Ancestors("")) })
}
