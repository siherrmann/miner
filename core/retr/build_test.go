package retr

import (
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/feed/feedtest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

func TestBuild(t *testing.T) {
	t.Run("indexes the documents at level embed with their exact channel", func(t *testing.T) {
		_, x := newIndex(t)
		d := x.D
		assert.Len(t, d.Blobs, 3)
		edges := map[string]bool{}
		for _, e := range d.XEdges {
			edges[d.XNodes[e.A].Key+" "+xTypeName(e.Typ)+" "+d.XNodes[e.B].Key] = true
		}
		assert.True(t, edges["fn:src/beta|Report calls fn:src/alpha|Compute"], "a call through an import: %v", edges)
		assert.True(t, edges["fn:src/alpha|Compute calls fn:src/alpha|Round"], "a call in the package")
		assert.True(t, edges["pkg:src/beta imports pkg:src/alpha"])
		assert.True(t, edges["pkg:src/alpha defines fn:src/alpha|Round"])
		assert.True(t, edges["sec:buch 1 allgemeines contains sec:buch 1 allgemeines > § 3 kuendigung"])
		assert.Len(t, edges, len(d.XEdges), "every edge once")
		assert.NoError(t, d.check())
	})
	t.Run("unchanged texts keep their vectors and only a new text is embedded", func(t *testing.T) {
		ws, _ := newIndex(t)
		n, err := feedtest.FillVectors(ctx, ws, fakeEmb{dim: 64}, "")
		require.NoError(t, err)
		assert.Zero(t, n, "nothing is pending")
		_, err = ws.Put(ctx, "tg.md", []byte(statuteText+"\n## § 4 Pacht\n\n(1) Die Pacht des Pachtvertrag ist wie die Miete zu zahlen und das lange genug, damit der Absatz zaehlt.\n"), "")
		require.NoError(t, err)
		var computed int
		rep := deriveWith(t, ws, &countEmb{fakeEmb: fakeEmb{dim: 64}, n: &computed})
		assert.Greater(t, computed, 0)
		assert.Less(t, computed, rep.Vectors/2)
	})
	t.Run("a chunk without a vector is open", func(t *testing.T) {
		ws, _ := newIndex(t)
		_, err := feed.DeleteVector(ctx, ws, nil)
		require.NoError(t, err)
		rep, err := Build(ctx, ws, BuildOptions{Blobs: embedBlobs(t, ws)})
		require.NoError(t, err)
		assert.Equal(t, rep.Chunks, rep.Open)
		assert.Zero(t, rep.Vectors)
	})
	t.Run("no document at level embed is an error", func(t *testing.T) {
		ws, _ := newIndex(t)
		_, err := Build(ctx, ws, BuildOptions{})
		assert.ErrorContains(t, err, "no document is at level embed")
	})
	t.Run("a document is read from the project folder while the file there is the blob", func(t *testing.T) {
		st := newStore(t)
		ws, _ := newIndexOn(t, st)
		h := blob.Sum([]byte(statuteText))
		require.NoError(t, st.Write(ctx, "proj/tg.md", []byte(statuteText)))
		// the blob store's copy is broken: only the project file can serve the bytes
		require.NoError(t, st.Write(ctx, ".miner/knowledge/blobs/"+h[:2]+"/"+h, []byte("broken")))
		_, err := feed.DeleteVector(ctx, ws, nil)
		require.NoError(t, err)
		_, err = Build(ctx, ws, BuildOptions{Dir: "proj", Blobs: embedBlobs(t, ws)})
		assert.NoError(t, err)
		_, err = Build(ctx, ws, BuildOptions{Dir: "elsewhere", Blobs: embedBlobs(t, ws)})
		assert.ErrorIs(t, err, blob.ErrCorrupt, "without the project file the broken blob is read")
	})
}

// embedBlobs returns the blobs of ws at level embed.
func embedBlobs(t *testing.T, ws *knowledge.Workspace) map[string]bool {
	t.Helper()
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)
	bl, err := feed.BlobLevels(ctx, ws, levels.Of)
	require.NoError(t, err)
	out := map[string]bool{}
	for h, l := range bl {
		if l == catalog.LevelEmbed {
			out[h] = true
		}
	}
	return out
}

func TestToU32(t *testing.T) {
	for _, v := range []int{0, 7, math.MaxUint32} {
		t.Run("converts "+strconv.Itoa(v), func(t *testing.T) {
			got, err := toU32(v, "chunks")
			require.NoError(t, err)
			assert.Equal(t, uint64(v), uint64(got))
		})
	}
	for _, v := range []int{-1, math.MaxUint32 + 1, math.MaxInt} {
		t.Run("refuses "+strconv.Itoa(v)+" instead of wrapping", func(t *testing.T) {
			_, err := toU32(v, "chunks")
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
}

func TestAppendUnique(t *testing.T) {
	t.Run("appends a new key", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, appendUnique([]string{"a"}, "b"))
	})
	t.Run("a key that is there is not appended again", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, appendUnique([]string{"a", "b"}, "a"))
	})
}

func TestLoadMeta(t *testing.T) {
	t.Run("reads the facet of a built index", func(t *testing.T) {
		ws, x := newIndex(t)
		m, ok := loadMeta(ctx, ws)
		require.True(t, ok)
		assert.Equal(t, dataVersion, m.Version)
		assert.Equal(t, len(x.D.Chunks), m.Chunks)
		assert.NotEmpty(t, m.Obj)
		assert.NotEmpty(t, m.Inputs)
	})
	t.Run("a facet that does not parse is no index", func(t *testing.T) {
		ws := emptyWS(t)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, MetaKey, "{") }))
		_, ok := loadMeta(ctx, ws)
		assert.False(t, ok)
	})
	t.Run("no facet is no index", func(t *testing.T) {
		_, ok := loadMeta(ctx, emptyWS(t))
		assert.False(t, ok)
	})
}

// emptyWS opens a workspace without documents on a local store.
func emptyWS(t *testing.T) *knowledge.Workspace {
	t.Helper()
	return openOn(t, newStore(t))
}

func TestDrop(t *testing.T) {
	t.Run("removes the object and the facet", func(t *testing.T) {
		ws, _ := newIndex(t)
		m, ok := loadMeta(ctx, ws)
		require.True(t, ok)
		Drop(ctx, ws)
		assert.False(t, Exists(ctx, ws))
		has, err := ws.Blobs.Has(ctx, m.Obj)
		require.NoError(t, err)
		assert.False(t, has)
	})
	t.Run("a workspace without an index stays as it is", func(t *testing.T) {
		ws := emptyWS(t)
		Drop(ctx, ws)
		assert.False(t, Exists(ctx, ws))
	})
}

func TestSuffixScore(t *testing.T) {
	t.Run("counts the shared trailing elements", func(t *testing.T) {
		assert.Equal(t, 3, suffixScore("gpuer/platform/rocm", "x/gpuer/platform/rocm"))
		assert.Equal(t, 1, suffixScore("other/rocm", "x/gpuer/platform/rocm"))
	})
	t.Run("different last elements share nothing", func(t *testing.T) {
		assert.Zero(t, suffixScore("a/b", "a/c"))
	})
}

func TestInputsSig(t *testing.T) {
	ws, _ := newIndex(t)
	blobs := embedBlobs(t, ws)
	vec, _, err := feed.GetVector(ctx, ws)
	require.NoError(t, err)
	sig, err := inputsSig(ctx, ws, vec, blobs)
	require.NoError(t, err)
	t.Run("the same inputs give the same signature", func(t *testing.T) {
		again, err := inputsSig(ctx, ws, vec, blobs)
		require.NoError(t, err)
		assert.Equal(t, sig, again)
		assert.Len(t, sig, 32)
	})
	t.Run("other vectors give another signature", func(t *testing.T) {
		other := vec
		other.Sum++
		s, err := inputsSig(ctx, ws, other, blobs)
		require.NoError(t, err)
		assert.NotEqual(t, sig, s)
	})
	t.Run("fewer documents give another signature", func(t *testing.T) {
		s, err := inputsSig(ctx, ws, vec, map[string]bool{})
		require.NoError(t, err)
		assert.NotEqual(t, sig, s)
	})
	t.Run("an alias gives another signature", func(t *testing.T) {
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.PutRow(ws.RootID, catalog.TableAlias, "c:miete", []byte("c:mieter"))
		}))
		s, err := inputsSig(ctx, ws, vec, blobs)
		require.NoError(t, err)
		assert.NotEqual(t, sig, s)
	})
}

func TestCurrent(t *testing.T) {
	ws, _ := newIndex(t)
	blobs := embedBlobs(t, ws)
	t.Run("an index built from the inputs of now is current", func(t *testing.T) {
		cur, err := Current(ctx, ws, blobs)
		require.NoError(t, err)
		assert.True(t, cur)
	})
	t.Run("other documents are not", func(t *testing.T) {
		cur, err := Current(ctx, ws, map[string]bool{"other": true})
		require.NoError(t, err)
		assert.False(t, cur)
	})
	t.Run("no documents are not", func(t *testing.T) {
		cur, err := Current(ctx, ws, nil)
		require.NoError(t, err)
		assert.False(t, cur)
	})
	t.Run("no index is not", func(t *testing.T) {
		cur, err := Current(ctx, emptyWS(t), blobs)
		require.NoError(t, err)
		assert.False(t, cur)
	})
}

func TestExists(t *testing.T) {
	t.Run("a built index exists", func(t *testing.T) {
		ws, _ := newIndex(t)
		assert.True(t, Exists(ctx, ws))
	})
	t.Run("a workspace without one has none", func(t *testing.T) {
		assert.False(t, Exists(ctx, emptyWS(t)))
	})
}
