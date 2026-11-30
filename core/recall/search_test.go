package recall

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

// question is the rows of a question of n rows near topic.
func (c *corpus) question(n, topic int) Question {
	q := Question{Rows: c.vectors(n, topic)}
	for i := range n {
		q.Tokens = append(q.Tokens, int32(i))
	}
	return q
}

// direct is the selection of k atoms for q computed on a cloud built in memory from the rows of the scope: what Search must give back
// from the persisted cloud.
func (c *corpus) direct(t testing.TB, q Question, k int) []Hit {
	t.Helper()
	v := c.view(t)
	bg, _, _, err := background(ctx, c.ws, testSig)
	require.NoError(t, err)
	offs := make([]int32, len(v.Offs))
	for i, o := range v.Offs {
		offs[i] = int32(o)
	}
	cl, _, err := buildCloud(ctx, v.D, offs, v.CopyRange, bg, uAt(filepath.Join(t.TempDir(), "u")))
	require.NoError(t, err)
	defer cl.close()
	qr := cl.newQuery(floatRows(q.Rows, v.D))
	qr.preselect()
	qr.similarity()
	qr.questionHubness()
	us := cl.unitScores(qr.scores(scoreContrast | scoreCSLS))
	var hits []Hit
	for _, f := range selectUnits(us, k) {
		if f >= 0 {
			hits = append(hits, Hit{Atom: v.Atoms[f], Score: us[f]})
		}
	}
	return hits
}

func TestSearch(t *testing.T) {
	c := newCorpus(t, newStore(t))

	t.Run("needs a built cloud", func(t *testing.T) {
		_, err := Search(ctx, c.ws, testSig, testScope, c.question(2, 1), 3)
		assert.ErrorIs(t, err, ErrNoCloud)
	})

	_, err := Build(ctx, c.ws, testSig, testScope)
	require.NoError(t, err)

	t.Run("selects the atoms of the question's topic first", func(t *testing.T) {
		hits, err := Search(ctx, c.ws, testSig, testScope, c.question(3, 2), 2)
		require.NoError(t, err)
		require.Len(t, hits, 2, "the two atoms of the topic")
		for _, h := range hits {
			assert.Equal(t, 2, topicOf(h.Atom), h.Atom.Path)
			assert.NotEmpty(t, h.Atom.Text)
		}
		assert.GreaterOrEqual(t, hits[0].Score, hits[1].Score)
	})

	t.Run("is the selection of the cloud built in memory", func(t *testing.T) {
		q := c.question(4, 1)
		hits, err := Search(ctx, c.ws, testSig, testScope, q, 5)
		require.NoError(t, err)
		assert.Equal(t, c.direct(t, q, 5), hits)
	})

	t.Run("a workspace on the same store reads the cloud", func(t *testing.T) {
		c.reopen(t)
		q := c.question(2, 3)
		hits, err := Search(ctx, c.ws, testSig, testScope, q, 4)
		require.NoError(t, err)
		assert.Equal(t, c.direct(t, q, 4), hits)
	})

	t.Run("k beyond the atoms gives every atom once", func(t *testing.T) {
		hits, err := Search(ctx, c.ws, testSig, testScope, c.question(1, 0), 1000)
		require.NoError(t, err)
		assert.Len(t, hits, len(c.atoms))
		seen := map[string]bool{}
		for _, h := range hits {
			assert.False(t, seen[h.Atom.Hash+h.Atom.Head])
			seen[h.Atom.Hash+h.Atom.Head] = true
		}
	})

	t.Run("k below one is one", func(t *testing.T) {
		hits, err := Search(ctx, c.ws, testSig, testScope, c.question(1, 0), 0)
		require.NoError(t, err)
		assert.Len(t, hits, 1)
	})

	t.Run("needs the cloud of the signature and the scope", func(t *testing.T) {
		_, err := Search(ctx, c.ws, "another model", testScope, c.question(1, 0), 3)
		assert.ErrorIs(t, err, ErrNoCloud)
		_, err = Search(ctx, c.ws, testSig, model.RowFilter{}, c.question(1, 0), 3)
		assert.ErrorIs(t, err, ErrNoCloud)
	})

	t.Run("refuses a question of another width or without rows", func(t *testing.T) {
		_, err := Search(ctx, c.ws, testSig, testScope, Question{Tokens: []int32{1}, Rows: make([]float32, testD+2)}, 3)
		assert.ErrorIs(t, err, errInvalid)
		_, err = Search(ctx, c.ws, testSig, testScope, Question{}, 3)
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestOpen(t *testing.T) {
	c := newCorpus(t, newStore(t))
	_, err := Build(ctx, c.ws, testSig, testScope)
	require.NoError(t, err)
	m, _, err := loadMeta(ctx, c.ws)
	require.NoError(t, err)

	t.Run("reads the object and maps U", func(t *testing.T) {
		o, cl, err := open(ctx, c.ws, m)
		require.NoError(t, err)
		defer cl.close()
		assert.Len(t, o.Atoms, len(c.atoms))
		assert.Len(t, cl.u, cl.n*cl.d*2)
	})

	t.Run("refuses a U of another size", func(t *testing.T) {
		p, err := c.ws.Cache().Path(m.U)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, []byte{1, 2}, 0o600))
		require.NoError(t, c.ws.Cache().Push(ctx, m.U))
		_, _, err = open(ctx, c.ws, m)
		assert.ErrorIs(t, err, errInvalid)
	})

	t.Run("a file the store lost is no cloud", func(t *testing.T) {
		require.NoError(t, c.ws.Cache().Remove(ctx, m.Object))
		_, _, err := open(ctx, c.ws, m)
		assert.ErrorIs(t, err, ErrNoCloud)
	})
}

// BenchmarkSearch measures a search of a 100-row question on the cloud of BenchmarkBuild's workspace.
func BenchmarkSearch(b *testing.B) {
	c := newSizedCorpus(b, newStore(b), 100, 64, 256)
	_, err := Build(ctx, c.ws, testSig, testScope)
	require.NoError(b, err)
	q := c.question(100, 1)
	b.ReportAllocs()
	for b.Loop() {
		hits, err := Search(ctx, c.ws, testSig, testScope, q, 10)
		require.NoError(b, err)
		require.Len(b, hits, 10)
	}
}
