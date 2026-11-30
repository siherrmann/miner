// Package feedtest is what a test (or a small program without a model runner) needs to play the role of the application in front of the miner: it computes the vectors and
// entities the library is waiting for with whatever embedder / extractor you give it and hands them in through core/feed. Production does the same with the model runner
// (the coder's core/retrieval); the miner itself never calls a model.
//
//	feed.UpdateEntity(ctx, ws, ext.Sig()) ; graph.Build(...)            // the graph build lists the atoms that wait for entities
//	feedtest.FillEntities(ctx, ws, ext) ; graph.Build(...)             // the entities are woven in
//	feedtest.FillVectors(ctx, ws, emb, "") ; retr.Build(...)           // the retrieval index holds the vectors
package feedtest

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// Embedder is the part of an embedder the helper needs.
type Embedder interface {
	Sig() string
	Docs(ctx context.Context, texts []string) ([][]float32, error)
}

// Extractor is the part of an entity extractor the helper needs.
type Extractor interface {
	Sig() string
	Extract(ctx context.Context, texts []string) ([][]feed.Span, error)
}

// FillVectors embeds the atoms the workspace still has no vector for and stores the vectors. dir is the folder of the project store the catalog paths are relative to (documents with store=tree are read from it; model.VectorFilter.Dir). It returns how many vectors
// it computed.
func FillVectors(ctx context.Context, ws *knowledge.Workspace, emb Embedder, dir string) (int, error) {
	pend, err := feed.ListVector(ctx, ws, model.VectorFilter{Sig: emb.Sig(), Dir: dir})
	if err != nil || len(pend) == 0 {
		return 0, err
	}
	texts, hashes := make([]string, len(pend)), make([]string, len(pend))
	for i, a := range pend {
		texts[i], hashes[i] = a.Text, a.Hash
	}
	vecs, err := emb.Docs(ctx, texts)
	if err != nil {
		return 0, err
	}
	return feed.CreateVector(ctx, ws, feed.VectorBatch{Sig: emb.Sig(), Hashes: hashes, Vecs: vecs})
}

// FillEntities reads the atoms the last graph build found without entities and stores the entities. The extractor must be the one in use (feed.UpdateEntity). It returns how many
// atoms it read.
func FillEntities(ctx context.Context, ws *knowledge.Workspace, ext Extractor) (int, error) {
	pend, err := feed.ListEntity(ctx, ws, model.EntityFilter{Sig: ext.Sig()})
	if err != nil || len(pend) == 0 {
		return 0, err
	}
	texts := make([]string, len(pend))
	for i, a := range pend {
		texts[i] = a.Text
	}
	spans, err := ext.Extract(ctx, texts)
	if err != nil {
		return 0, err
	}
	if len(spans) != len(pend) {
		return 0, fmt.Errorf("feedtest: the extractor answered %d of %d atoms", len(spans), len(pend))
	}
	items := make([]feed.AtomEntities, len(pend))
	for i, a := range pend {
		items[i] = feed.AtomEntities{Hash: a.Hash, Spans: append([]feed.Span{}, spans[i]...)}
	}
	return feed.CreateEntity(ctx, ws, ext.Sig(), items)
}
