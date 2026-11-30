package feedtest_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/feed/feedtest"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store/local"
)

var ctx = context.Background()

// fakeEmbedder gives every text the vector (length, 1) or fails with err.
type fakeEmbedder struct {
	sig   string
	err   error
	calls int
}

func (e *fakeEmbedder) Sig() string { return e.sig }

func (e *fakeEmbedder) Docs(_ context.Context, texts []string) ([][]float32, error) {
	e.calls++
	if e.err != nil {
		return nil, e.err
	}
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = []float32{float32(len(s)), 1}
	}
	return out, nil
}

// fakeExtractor finds the word Vermieter as a person, answers only the first short atoms when short is set, or fails with err.
type fakeExtractor struct {
	sig   string
	err   error
	short int
}

func (e *fakeExtractor) Sig() string { return e.sig }

func (e *fakeExtractor) Extract(_ context.Context, texts []string) ([][]feed.Span, error) {
	if e.err != nil {
		return nil, e.err
	}
	if e.short > 0 {
		texts = texts[:len(texts)-e.short]
	}
	out := make([][]feed.Span, len(texts))
	for i, s := range texts {
		if j := strings.Index(s, "Vermieter"); j >= 0 {
			out[i] = []feed.Span{{Start: j, End: j + len("Vermieter"), Label: "person", Score: 0.9}}
		}
	}
	return out, nil
}

// workspace holds three ingested atoms in the folder docs at the given level, graph built.
func workspace(t *testing.T, level string) *knowledge.Workspace {
	t.Helper()
	st, err := local.New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close(ctx) })
	_, err = (&ingest.Ingester{WS: ws}).CreateDoc(ctx, "docs", ingest.Doc{Origin: "a", Atoms: []ingest.Atom{
		{Text: "Der Vermieter uebergibt die Wohnung in gutem Zustand."},
		{Text: "Der Mieter zahlt die Miete zu Beginn des Monats."},
		{Text: "Schaeden zeigt der Mieter dem Vermieter sofort an."},
	}})
	require.NoError(t, err)
	require.NoError(t, ws.UpdateAttrs(ctx, "docs", knowledge.Attrs{Level: level}))
	build(t, ws)
	return ws
}

// build runs the graph build of the workspace.
func build(t *testing.T, ws *knowledge.Workspace) {
	t.Helper()
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	levels, err := ws.Levels(ctx)
	require.NoError(t, err)
	_, err = graph.Build(ctx, ws, graph.Options{Engine: eng, Level: levels.Of})
	require.NoError(t, err)
}

func TestFillVectors(t *testing.T) {
	t.Run("embeds the pending atoms and stores their vectors", func(t *testing.T) {
		ws := workspace(t, catalog.LevelEmbed)
		emb := &fakeEmbedder{sig: "emb1"}
		n, err := feedtest.FillVectors(ctx, ws, emb, "")
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		info, ok, err := feed.GetVector(ctx, ws)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "emb1", info.Sig)
		assert.Equal(t, 2, info.Dim)
	})
	t.Run("nothing pending calls no embedder", func(t *testing.T) {
		ws := workspace(t, catalog.LevelEmbed)
		_, err := feedtest.FillVectors(ctx, ws, &fakeEmbedder{sig: "emb1"}, "")
		require.NoError(t, err)
		emb := &fakeEmbedder{sig: "emb1"}
		n, err := feedtest.FillVectors(ctx, ws, emb, "")
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.Zero(t, emb.calls)
	})
	t.Run("the error of the embedder is returned", func(t *testing.T) {
		ws := workspace(t, catalog.LevelEmbed)
		boom := errors.New("boom")
		_, err := feedtest.FillVectors(ctx, ws, &fakeEmbedder{sig: "emb1", err: boom}, "")
		assert.ErrorIs(t, err, boom)
	})
	t.Run("another embedder than the stored one is refused", func(t *testing.T) {
		ws := workspace(t, catalog.LevelEmbed)
		_, err := feedtest.FillVectors(ctx, ws, &fakeEmbedder{sig: "emb1"}, "")
		require.NoError(t, err)
		_, err = feedtest.FillVectors(ctx, ws, &fakeEmbedder{sig: "emb2"}, "")
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
}

func TestFillEntities(t *testing.T) {
	open := func(t *testing.T) *knowledge.Workspace {
		ws := workspace(t, catalog.LevelEnts)
		require.NoError(t, feed.UpdateEntity(ctx, ws, "ext1"))
		build(t, ws)
		return ws
	}

	t.Run("reads the open atoms and stores their entities", func(t *testing.T) {
		ws := open(t)
		n, err := feedtest.FillEntities(ctx, ws, &fakeExtractor{sig: "ext1"})
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: "ext1"})
		require.NoError(t, err)
		assert.Empty(t, pend)
	})
	t.Run("nothing open reads nothing", func(t *testing.T) {
		ws := workspace(t, catalog.LevelEnts)
		n, err := feedtest.FillEntities(ctx, ws, &fakeExtractor{sig: ""})
		require.NoError(t, err)
		assert.Zero(t, n)
	})
	t.Run("an extractor other than the one in use is refused", func(t *testing.T) {
		ws := open(t)
		_, err := feedtest.FillEntities(ctx, ws, &fakeExtractor{sig: "ext2"})
		assert.ErrorIs(t, err, feed.ErrSigChanged)
	})
	t.Run("the error of the extractor is returned", func(t *testing.T) {
		ws := open(t)
		boom := errors.New("boom")
		_, err := feedtest.FillEntities(ctx, ws, &fakeExtractor{sig: "ext1", err: boom})
		assert.ErrorIs(t, err, boom)
	})
	t.Run("an extractor that answers fewer atoms than it was given is an error", func(t *testing.T) {
		ws := open(t)
		_, err := feedtest.FillEntities(ctx, ws, &fakeExtractor{sig: "ext1", short: 1})
		assert.ErrorContains(t, err, "answered 2 of 3")
	})
}
