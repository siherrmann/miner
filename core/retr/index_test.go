package retr

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/feed/feedtest"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

var ctx = context.Background()

// newStore is a store/local store of a fresh temporary folder, closed when
// the test ends.
func newStore(t testing.TB) store.Store {
	t.Helper()
	return folderStore(t, t.TempDir())
}

// folderStore is the store/local store of the folder dir, closed when the
// test ends.
func folderStore(t testing.TB, dir string) store.Store {
	t.Helper()
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	return st
}

// openOn opens an empty workspace on st, closed when the test ends.
func openOn(t testing.TB, st store.Store) *knowledge.Workspace {
	t.Helper()
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close(ctx) })
	return ws
}

// fakeEmb embeds a text as a hashed bag of folded words (unit length): a
// deterministic stand-in for EmbeddingGemma 2 in the tests, so the index and the
// vector search run without a model.
type fakeEmb struct{ dim int }

// Sig is the signature of the fake embedder.
func (f fakeEmb) Sig() string { return "fake-bow" }
func (f fakeEmb) Dim() int    { return f.dim }
func (f fakeEmb) vec(t string) []float32 {
	v := make([]float32, f.dim)
	for _, w := range Tokens(t) {
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%uint32(f.dim)]++
	}
	var n float64
	for _, x := range v {
		n += float64(x * x)
	}
	if n == 0 {
		v[0], n = 1, 1
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(n))
	}
	return v
}
func (f fakeEmb) Docs(_ context.Context, ts []string) ([][]float32, error) {
	out := make([][]float32, len(ts))
	for i, t := range ts {
		out[i] = f.vec(t)
	}
	return out, nil
}
func (f fakeEmb) embed(ts []string) [][]float32 {
	out, _ := f.Docs(nil, ts)
	return out
}

// capsModel marks every capitalised word of 5+ letters as an entity.
type capsModel struct{}

func (capsModel) Sig() string { return "caps" }
func (capsModel) Extract(_ context.Context, texts []string) ([][]ents.Span, error) {
	out := make([][]ents.Span, len(texts))
	for i, t := range texts {
		for _, w := range wordSpans(t) {
			out[i] = append(out[i], ents.Span{Start: w[0], End: w[1], Label: "concept or term", Score: 0.9})
		}
	}
	return out, nil
}

// wordSpans returns the byte ranges of the capitalised words of 5+ letters of t.
func wordSpans(t string) [][2]int {
	var out [][2]int
	start := -1
	for i, r := range t + " " {
		isL := r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
		if isL && start < 0 {
			start = i
		}
		if !isL && start >= 0 {
			if i-start >= 5 && t[start] >= 'A' && t[start] <= 'Z' {
				out = append(out, [2]int{start, i})
			}
			start = -1
		}
	}
	return out
}

const statuteText = `---
Title: Testgesetz
jurabk: TG
---

# Buch 1 Allgemeines

## § 1 Kaufvertrag

(1) Der Verkaeufer eines Kaufvertrag muss die Sache uebergeben und das Eigentum verschaffen. Der Kaeufer muss den Kaufpreis zahlen und die Sache abnehmen. Das ist die Pflicht beider Parteien.

## § 2 Mietvertrag

(1) Der Vermieter eines Mietvertrag muss dem Mieter den Gebrauch der Mietsache gewaehren. Der Mieter muss die Miete zahlen. Fuer die Kuendigung gilt § 1 entsprechend und § 3.

## § 3 Kuendigung

(1) Die Kuendigung des Mietvertrag bedarf der Schriftform. Die Kuendigungsfrist betraegt drei Monate zum Ende eines Kalendermonats.
`

const goA = `package alpha

// Compute adds up the prices of an order and returns the total price.
func Compute(prices []int) int {
	total := 0
	for _, p := range prices {
		total += p
	}
	return Round(total)
}

// Round rounds a price to full units.
func Round(x int) int { return x }
`

const goB = `package beta

import "example.com/alpha"

// Report prints the total price of an order for the customer.
func Report(prices []int) int {
	return alpha.Compute(prices)
}

func Other(prices []int) int {
	return alpha.Compute(prices) + alpha.Compute(nil)
}
`

// newIndex indexes the statute and the two Go files at level embed and opens the index.
func newIndex(t *testing.T) (*knowledge.Workspace, *Index) {
	t.Helper()
	return newIndexOn(t, newStore(t))
}

// newIndexOn is newIndex on the store st.
func newIndexOn(t *testing.T, st store.Store) (*knowledge.Workspace, *Index) {
	t.Helper()
	ws := openOn(t, st)
	require.NoError(t, ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	require.NoError(t, ws.UpdateAttrs(ctx, "src", knowledge.Attrs{Pipeline: catalog.PipelineCode}))
	for p, txt := range map[string]string{"tg.md": statuteText, "src/alpha/a.go": goA, "src/beta/b.go": goB} {
		_, err := ws.Put(ctx, p, []byte(txt), "")
		require.NoError(t, err)
	}
	require.NoError(t, ws.UpdateAttrs(ctx, "", knowledge.Attrs{Level: catalog.LevelEmbed}))
	rep := derive(t, ws)
	require.GreaterOrEqual(t, rep.Chunks, 4)
	require.Zero(t, rep.Open, "every chunk got its vector")
	x, err := Open(ctx, ws, OpenOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { x.Close() })
	return ws, x
}

// countEmb counts the texts it embeds.
type countEmb struct {
	fakeEmb
	n *int
}

func (c *countEmb) Docs(ctx context.Context, ts []string) ([][]float32, error) {
	*c.n += len(ts)
	return c.fakeEmb.Docs(ctx, ts)
}

// derive plays the application in front of the library: the graph build with the entities in use, the entities and the vectors the library waits for, the retrieval index.
func derive(t *testing.T, ws *knowledge.Workspace) BuildReport {
	return deriveWith(t, ws, fakeEmb{dim: 64})
}

func deriveWith(t *testing.T, ws *knowledge.Workspace, emb feedtest.Embedder) BuildReport {
	t.Helper()
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)
	require.NoError(t, feed.UpdateEntity(ctx, ws, capsModel{}.Sig()))
	_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: levels.Of})
	require.NoError(t, err)
	_, err = feedtest.FillEntities(ctx, ws, capsModel{})
	require.NoError(t, err)
	_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: levels.Of})
	require.NoError(t, err)
	_, err = feedtest.FillVectors(ctx, ws, emb, "")
	require.NoError(t, err)
	bl, err := feed.BlobLevels(ctx, ws, levels.Of)
	require.NoError(t, err)
	blobs := map[string]bool{}
	for h, l := range bl {
		blobs[h] = l == catalog.LevelEmbed
	}
	rep, err := Build(ctx, ws, BuildOptions{Blobs: blobs})
	require.NoError(t, err)
	return rep
}

func TestOpen(t *testing.T) {
	ws, x := newIndex(t)
	t.Run("loads the data, the vectors and the graph", func(t *testing.T) {
		assert.Equal(t, dataVersion, x.D.Version)
		assert.Equal(t, len(x.D.VecHash), x.flat.n)
		require.NotNil(t, x.g)
		assert.NotNil(t, x.g.Seg)
		assert.Len(t, x.entSeg, len(x.D.EntKeys))
		assert.Len(t, x.hub, len(x.D.EntKeys))
	})
	t.Run("entities of the segment have their node", func(t *testing.T) {
		mapped := 0
		for i, k := range x.D.EntKeys {
			if x.entSeg[i] >= 0 {
				mapped++
				assert.Equal(t, k, x.g.Seg.Key(int(x.entSeg[i])))
			}
		}
		assert.Greater(t, mapped, 0)
	})
	t.Run("a workspace without an index is an error", func(t *testing.T) {
		_, err := Open(ctx, emptyWS(t), OpenOptions{})
		assert.ErrorContains(t, err, "no retrieval index")
	})
	t.Run("a search dimension cuts the vectors", func(t *testing.T) {
		y, err := Open(ctx, ws, OpenOptions{SearchDim: 16})
		require.NoError(t, err)
		defer y.Close()
		assert.Equal(t, 16, y.flat.dim)
		assert.Equal(t, 64, y.D.Dim, "the stored length stays the index's")
	})
}

func TestIndex_Close(t *testing.T) {
	t.Run("a nil index closes", func(t *testing.T) {
		var x *Index
		assert.NoError(t, x.Close())
	})
	t.Run("an open index closes", func(t *testing.T) {
		ws, _ := newIndex(t)
		x, err := Open(ctx, ws, OpenOptions{})
		require.NoError(t, err)
		assert.NoError(t, x.Close())
	})
}

func TestIndex_coarseList(t *testing.T) {
	_, x := newIndex(t)
	t.Run("lists the coarse communities with their members", func(t *testing.T) {
		cs := x.coarseList()
		require.NotEmpty(t, cs)
		assert.Contains(t, cs[0].Members, "c:kuendigung")
		assert.Zero(t, cs[0].Parent, "a coarse community has no parent")
	})
	t.Run("the list is cached", func(t *testing.T) {
		assert.Same(t, &x.coarseList()[0], &x.coarseList()[0])
	})
}

func TestIndex_communityList(t *testing.T) {
	_, x := newIndex(t)
	t.Run("lists the fine communities with their parent", func(t *testing.T) {
		cs := x.communityList()
		require.NotEmpty(t, cs)
		assert.Contains(t, cs[0].Members, "c:mietvertrag")
		assert.NotZero(t, cs[0].Parent)
	})
	t.Run("the list is cached", func(t *testing.T) {
		assert.Same(t, &x.communityList()[0], &x.communityList()[0])
	})
	t.Run("an index without a graph has none", func(t *testing.T) {
		assert.Nil(t, (&Index{}).communityList())
	})
}

func TestIndex_path(t *testing.T) {
	_, x := newIndex(t)
	t.Run("is the path of the chunk's blob", func(t *testing.T) {
		for c, ch := range x.D.Chunks {
			assert.Equal(t, x.D.Blobs[ch.Blob].Path, x.path(c))
		}
		assert.Equal(t, "tg.md", x.path(len(x.D.Chunks)-1))
	})
}

func TestIndex_blobBytes(t *testing.T) {
	ws, x := newIndex(t)
	bi := x.D.Chunks[len(x.D.Chunks)-1].Blob
	t.Run("returns the bytes of the blob", func(t *testing.T) {
		b, err := x.blobBytes(ctx, bi)
		require.NoError(t, err)
		assert.Equal(t, statuteText, string(b))
	})
	t.Run("keeps the bytes in the cache", func(t *testing.T) {
		_, err := x.blobBytes(ctx, bi)
		require.NoError(t, err)
		assert.Contains(t, x.cache, bi)
	})
	t.Run("a cached blob is not read again", func(t *testing.T) {
		x.cache[bi] = []byte("cached")
		b, err := x.blobBytes(ctx, bi)
		require.NoError(t, err)
		assert.Equal(t, "cached", string(b))
		delete(x.cache, bi)
	})
	t.Run("the cache holds at most 32 blobs", func(t *testing.T) {
		y := &Index{D: &Data{}, ws: ws, cache: map[uint32][]byte{}}
		for i := 0; i < 40; i++ {
			h, err := ws.Blobs.Put(ctx, []byte(fmt.Sprintf("blob %d", i)))
			require.NoError(t, err)
			y.D.Blobs = append(y.D.Blobs, Blob{Hash: h})
			_, err = y.blobBytes(ctx, uint32(i))
			require.NoError(t, err)
		}
		assert.Len(t, y.cache, 32)
		assert.NotContains(t, y.cache, uint32(0), "the oldest blob left")
	})
}

func TestReadBlob(t *testing.T) {
	st := newStore(t)
	ws := openOn(t, st)
	h, err := ws.Blobs.Put(ctx, []byte("stored"))
	require.NoError(t, err)
	require.NoError(t, st.Write(ctx, "proj/a.go", []byte("tree")))
	t.Run("a stored blob comes from the blob store", func(t *testing.T) {
		b, err := readBlob(ctx, ws, "proj", Blob{Hash: h, Path: "a.go"})
		require.NoError(t, err)
		assert.Equal(t, "stored", string(b))
	})
	t.Run("a tree blob comes from the project folder", func(t *testing.T) {
		b, err := readBlob(ctx, ws, "proj", Blob{Hash: blob.Sum([]byte("tree")), Path: "a.go", Tree: true})
		require.NoError(t, err)
		assert.Equal(t, "tree", string(b))
	})
	t.Run("a changed tree file is an error", func(t *testing.T) {
		_, err := readBlob(ctx, ws, "proj", Blob{Hash: h, Path: "a.go", Tree: true})
		assert.ErrorIs(t, err, knowledge.ErrChanged)
	})
	t.Run("a missing blob is an error", func(t *testing.T) {
		_, err := readBlob(ctx, ws, "proj", Blob{Hash: blob.Sum([]byte("nothing"))})
		assert.Error(t, err)
	})
}

func TestIndex_text(t *testing.T) {
	ws, x := newIndex(t)
	raw, err := fileBytes(ctx, ws, "tg.md")
	require.NoError(t, err)
	c := len(x.D.Chunks) - 1
	t.Run("is the bytes of the chunk with its first line", func(t *testing.T) {
		txt, line, err := x.text(ctx, c)
		require.NoError(t, err)
		ch := x.D.Chunks[c]
		assert.Equal(t, string(raw[ch.Start:ch.End]), txt)
		assert.Equal(t, 1+strings.Count(string(raw[:ch.Start]), "\n"), line)
	})
	t.Run("a chunk beyond its blob is an error", func(t *testing.T) {
		x.cache[x.D.Chunks[c].Blob] = []byte("short")
		_, _, err := x.text(ctx, c)
		assert.ErrorContains(t, err, "outside its blob")
		delete(x.cache, x.D.Chunks[c].Blob)
	})
}

func TestIndex_chunkEntities(t *testing.T) {
	_, x := newIndex(t)
	t.Run("names the entities mentioned in the chunk", func(t *testing.T) {
		c := len(x.D.Chunks) - 1
		var keys []string
		for _, e := range x.chunkEntities(c) {
			keys = append(keys, x.D.EntKeys[e])
		}
		assert.Contains(t, keys, "c:kuendigung")
		assert.Contains(t, keys, "c:schriftform")
	})
}

// fileBytes returns the bytes the catalog holds for the file p.
func fileBytes(ctx context.Context, ws *knowledge.Workspace, p string) ([]byte, error) {
	var e catalog.Entry
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		e, err = tx.GetEntry(ws.RootID, p)
		return err
	}); err != nil {
		return nil, err
	}
	return ws.Blobs.Get(ctx, e.Blob)
}
