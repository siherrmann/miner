package recall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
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

const (
	testSig = "test-model|tap=14"
	testD   = 8
)

// testScope is the scope of the tests' clouds: every atom but the test files.
var testScope = model.RowFilter{NoTests: true}

// pendingIn is scope asking for the atoms without rows under sig.
func pendingIn(scope model.RowFilter, sig string) model.RowFilter {
	scope.Sig, scope.Pending = sig, true
	return scope
}

// corpus is a workspace whose atoms have rows of width d and background rows handed in for testSig.
type corpus struct {
	ws    *knowledge.Workspace
	st    store.Store
	atoms []model.RowAtom
	rnd   *genRand
	d     int
	rows  int    // the fewest rows of an atom
	tmp   string // a folder that lives as long as the corpus: the cache folders of reopen
	opens int
}

// openOn opens the workspace of st with the cache folder cache, closed when the test ends.
func openOn(t testing.TB, st store.Store, cache string) *knowledge.Workspace {
	t.Helper()
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", cache)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ws.Close(ctx)) })
	return ws
}

// index derives the mention sets of the workspace's documents (the atoms).
func index(t testing.TB, ws *knowledge.Workspace) {
	t.Helper()
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)
	_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: levels.Of})
	require.NoError(t, err)
}

// topicDoc is a document of paragraphs about one topic.
func topicDoc(topic string, paragraphs int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", topic)
	for p := 0; p < paragraphs; p++ {
		fmt.Fprintf(&b, "Paragraph %d about %s: the %s reads the %s and hands it to the next %s, %d times over.\n\n", p, topic, topic, topic, topic, p+1)
	}
	return b.String()
}

// newCorpus is newSizedCorpus of a few paragraphs per document and 3 to 6 rows of width testD per atom.
func newCorpus(t testing.TB, st store.Store) *corpus { return newSizedCorpus(t, st, 3, 3, testD) }

// newSizedCorpus puts documents about four topics of paragraphs+i paragraphs (and one test file, outside testScope) into a workspace on st,
// hands in rows+0..3 rows of width d for every atom -- rows near the vector of the atom's document topic -- and the background rows, and
// configures testSig and testScope.
func newSizedCorpus(t testing.TB, st store.Store, paragraphs, rows, d int) *corpus {
	t.Helper()
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	c := &corpus{ws: ws, st: st, rnd: &genRand{s: 99}, d: d, rows: rows, tmp: t.TempDir()}
	t.Cleanup(func() { require.NoError(t, c.ws.Close(ctx)) }) // the workspace of the corpus when the test ends (reopen replaces it)
	require.NoError(t, c.ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	for i, topic := range []string{"compiler", "scheduler", "allocator", "tokenizer"} {
		_, err := c.ws.Put(ctx, fmt.Sprintf("docs/%d-%s.md", i, topic), []byte(topicDoc(topic, paragraphs+i)), "")
		require.NoError(t, err)
	}
	_, err = c.ws.Put(ctx, "docs/parser_test.go", []byte("package docs\n\n// TestParse checks the parser.\nfunc TestParse(t *testing.T) {}\n"), "")
	require.NoError(t, err)
	index(t, c.ws)
	c.handRows(t)
	require.NoError(t, CreateBackground(ctx, c.ws, testSig, []int32{1, 2, 3}, c.vectors(3, -1)))
	require.NoError(t, UpdateRecall(ctx, c.ws, testSig, testScope))
	c.atoms = c.view(t).Atoms
	return c
}

// vectors are n rows near the topic vector of topic (-1: no topic).
func (c *corpus) vectors(n, topic int) []float32 {
	center := make([]float32, c.d)
	if topic >= 0 {
		center[topic%c.d] = 2
	}
	out := make([]float32, 0, n*c.d)
	for range n {
		for j := range c.d {
			out = append(out, center[j]+0.25*c.rnd.unit())
		}
	}
	return out
}

// topicOf is the topic of an atom: the number its document's name starts with.
func topicOf(a model.RowAtom) int {
	var i int
	_, _ = fmt.Sscanf(path.Base(a.Path), "%d-", &i)
	return i
}

// handRows hands in the rows of every atom of the scope that has none: rows to rows+3 rows near the topic of its document.
func (c *corpus) handRows(t testing.TB) {
	t.Helper()
	pending, err := feed.ListRow(ctx, c.ws, pendingIn(testScope, testSig))
	require.NoError(t, err)
	var items []feed.AtomRows
	for i, a := range pending {
		n := c.rows + i%4
		it := feed.AtomRows{Atom: a, Rows: c.vectors(n, topicOf(a))}
		for r := range n {
			it.Tokens = append(it.Tokens, int32(100*i+r))
		}
		items = append(items, it)
	}
	_, err = feed.CreateRow(ctx, c.ws, testSig, items)
	require.NoError(t, err)
}

// reopen closes the workspace, which pushes its catalog, and opens it again on the same store with an empty cache folder: what another
// machine sees.
func (c *corpus) reopen(t testing.TB) {
	t.Helper()
	require.NoError(t, c.ws.Close(ctx))
	c.opens++
	ws, err := knowledge.Open(ctx, c.st, ".miner/knowledge", path.Join(c.tmp, fmt.Sprint(c.opens)))
	require.NoError(t, err)
	c.ws = ws
}

// view maps the rows of the scope.
func (c *corpus) view(t testing.TB) *feed.RowView {
	t.Helper()
	v, err := feed.OpenRow(ctx, c.ws, testSig, testScope)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, v.Close()) })
	return v
}

// stored reports whether the store holds the file rel of the workspace folder.
func (c *corpus) stored(t testing.TB, rel string) bool {
	t.Helper()
	_, err := c.st.Stat(ctx, path.Join(".miner/knowledge", rel))
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	require.NoError(t, err)
	return true
}

func TestBuild(t *testing.T) {
	c := newCorpus(t, newStore(t))
	rep, err := Build(ctx, c.ws, testSig, testScope)
	require.NoError(t, err)
	m, ok, err := loadMeta(ctx, c.ws)
	require.NoError(t, err)
	require.True(t, ok)

	t.Run("builds the cloud of the scope's rows and pushes its files", func(t *testing.T) {
		v := c.view(t)
		assert.True(t, rep.Built)
		assert.False(t, rep.Current)
		assert.Equal(t, v.N, rep.Rows)
		assert.Equal(t, len(c.atoms), rep.Units)
		assert.Equal(t, testD, rep.Width)
		assert.Equal(t, clusterCount(v.N), rep.Clusters)
		assert.Positive(t, rep.Bytes)
		assert.True(t, c.stored(t, m.U))
		assert.True(t, c.stored(t, m.Object))
		for _, a := range c.atoms {
			assert.False(t, a.Test, "the scope leaves the test file out")
		}
	})

	t.Run("keeps a cloud of the same inputs", func(t *testing.T) {
		again, err := Build(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		assert.True(t, again.Current)
		assert.False(t, again.Built)
	})

	t.Run("builds again when an atom changed and removes the old files", func(t *testing.T) {
		_, err := c.ws.Put(ctx, "docs/4-linker.md", []byte(topicDoc("linker", 2)), "")
		require.NoError(t, err)
		index(t, c.ws)
		c.handRows(t)
		rep, err := Build(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		assert.True(t, rep.Built)
		now, _, err := loadMeta(ctx, c.ws)
		require.NoError(t, err)
		assert.NotEqual(t, m.Inputs, now.Inputs)
		assert.False(t, c.stored(t, m.U))
		assert.False(t, c.stored(t, m.Object))
		assert.True(t, c.stored(t, now.U))
	})

	t.Run("atoms without rows are a MissingRowsError", func(t *testing.T) {
		_, err := c.ws.Put(ctx, "docs/5-cache.md", []byte(topicDoc("cache", 1)), "")
		require.NoError(t, err)
		index(t, c.ws)
		_, err = Build(ctx, c.ws, testSig, testScope)
		var missing *feed.MissingRowsError
		assert.ErrorAs(t, err, &missing)
		c.handRows(t)
	})

	t.Run("needs the background rows of the signature", func(t *testing.T) {
		_, err := Build(ctx, c.ws, "another model", testScope)
		assert.ErrorIs(t, err, ErrNoBackground)
	})

	t.Run("refuses background rows of another width", func(t *testing.T) {
		require.NoError(t, CreateBackground(ctx, c.ws, testSig, []int32{1}, make([]float32, testD+1)))
		_, err := Build(ctx, c.ws, testSig, testScope)
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestLoadMeta(t *testing.T) {
	c := newCorpus(t, newStore(t))

	t.Run("is nothing before a build", func(t *testing.T) {
		_, ok, err := loadMeta(ctx, c.ws)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("names the built cloud", func(t *testing.T) {
		_, err := Build(ctx, c.ws, testSig, testScope)
		require.NoError(t, err)
		m, ok, err := loadMeta(ctx, c.ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, version, m.Version)
		assert.Equal(t, testSig, m.Sig)
		assert.Equal(t, filesDir+"/"+m.Inputs+".u", m.U)
	})

	t.Run("refuses a facet that does not parse", func(t *testing.T) {
		require.NoError(t, c.ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, c.ws.RootID, metaCloud, "{") }))
		_, _, err := loadMeta(ctx, c.ws)
		assert.Error(t, err)
	})
}

func TestInputs(t *testing.T) {
	c := newCorpus(t, newStore(t))
	v := c.view(t)
	base := inputs(testSig, testScope, "bg", v)

	t.Run("is fixed by the inputs", func(t *testing.T) {
		assert.Equal(t, base, inputs(testSig, model.RowFilter{NoTests: true, SkipExt: []string{}}, "bg", v))
	})

	t.Run("changes with the signature, the scope and the background", func(t *testing.T) {
		assert.NotEqual(t, base, inputs("other", testScope, "bg", v))
		assert.NotEqual(t, base, inputs(testSig, model.RowFilter{}, "bg", v))
		assert.NotEqual(t, base, inputs(testSig, testScope, "other", v))
	})

	t.Run("changes with the place of an atom", func(t *testing.T) {
		moved := *v
		moved.Atoms = append([]model.RowAtom(nil), v.Atoms...)
		moved.Atoms[0].Line++
		assert.NotEqual(t, base, inputs(testSig, testScope, "bg", &moved))
	})
}

func TestPersist(t *testing.T) {
	c := newCorpus(t, newStore(t))
	m := meta{Version: version, Sig: testSig, Scope: testScope, Inputs: "x", Object: filesDir + "/x.cloud", U: filesDir + "/x.u"}
	uPath, err := c.ws.Cache().Path(m.U)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(path.Dir(uPath), 0o700))
	require.NoError(t, os.WriteFile(uPath, make([]byte, 4*2*2), 0o600))

	t.Run("pushes both files and names them in the facet", func(t *testing.T) {
		n, err := persist(ctx, c.ws, m, smallObject(), 16)
		require.NoError(t, err)
		assert.Greater(t, n, int64(16))
		assert.True(t, c.stored(t, m.U))
		assert.True(t, c.stored(t, m.Object))
		got, ok, err := loadMeta(ctx, c.ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, m, got)
	})

	t.Run("needs U in the cache", func(t *testing.T) {
		m := m
		m.U = filesDir + "/missing.u"
		_, err := persist(ctx, c.ws, m, smallObject(), 16)
		assert.Error(t, err)
	})
}

// BenchmarkBuild measures a whole build of a workspace on a local store: 400 atoms of 64 to 67 rows of width 256 (about 26000 rows).
func BenchmarkBuild(b *testing.B) {
	c := newSizedCorpus(b, newStore(b), 100, 64, 256)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		require.NoError(b, c.ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return tx.DeleteRow(c.ws.RootID, catalog.TableMeta, metaCloud) }))
		b.StartTimer()
		rep, err := Build(ctx, c.ws, testSig, testScope)
		require.NoError(b, err)
		require.True(b, rep.Built)
	}
}

func TestRowOffset(t *testing.T) {
	for _, o := range []int{0, 5, maxRows} {
		t.Run("converts "+strconv.Itoa(o), func(t *testing.T) {
			got, err := rowOffset(o)
			require.NoError(t, err)
			assert.Equal(t, o, int(got))
		})
	}
	for _, o := range []int{-1, maxRows + 1} {
		t.Run("refuses "+strconv.Itoa(o)+" instead of wrapping", func(t *testing.T) {
			_, err := rowOffset(o)
			assert.ErrorIs(t, err, errInvalid)
		})
	}
}
