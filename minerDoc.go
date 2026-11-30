package miner

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// CreateDoc stores the document d in its scope: a document of the same origin
// is replaced, an unchanged one is not touched. The scope is a knowledge
// folder, configured on first use.
func (m *Miner) CreateDoc(ctx context.Context, d *model.Doc) (*ingest.Report, error) {
	if err := model.Validate(d, model.TagCreate); err != nil {
		return nil, err
	}
	var rep ingest.Report
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		g := &ingest.Ingester{WS: ws, VectorSig: d.VectorSig, EntitiesSig: d.EntitySig}
		rep, err = g.CreateDoc(ctx, d.Scope, docOf(*d))
		return err
	})
	return &rep, err
}

// UpdateDoc makes the scope hold exactly the documents docs: new and changed
// origins are stored, origins no longer in docs are removed. Every document
// names the scope and carries the same signatures.
func (m *Miner) UpdateDoc(ctx context.Context, scope string, docs []model.Doc) (*ingest.Report, error) {
	want := make([]ingest.Doc, len(docs))
	var vectorSig, entitySig string
	for i := range docs {
		d := &docs[i]
		if err := model.Validate(d, model.TagUpdate); err != nil {
			return nil, err
		}
		if d.Scope != scope {
			return nil, fmt.Errorf("%w: document %q is of the scope %q, not %q", model.ErrInvalid, d.Origin, d.Scope, scope)
		}
		if i > 0 && (d.VectorSig != vectorSig || d.EntitySig != entitySig) {
			return nil, fmt.Errorf("%w: document %q carries other signatures than the first", model.ErrInvalid, d.Origin)
		}
		vectorSig, entitySig = d.VectorSig, d.EntitySig
		want[i] = docOf(*d)
	}
	var rep ingest.Report
	err := m.feed(ctx, func(ws *knowledge.Workspace) (err error) {
		g := &ingest.Ingester{WS: ws, VectorSig: vectorSig, EntitiesSig: entitySig}
		rep, err = g.UpdateDoc(ctx, scope, want)
		return err
	})
	return &rep, err
}

// ListDoc lists the origins stored in the scope, sorted.
func (m *Miner) ListDoc(ctx context.Context, scope string) ([]string, error) {
	var out []string
	err := m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		out, err = (&ingest.Ingester{WS: ws}).ListDoc(ctx, scope)
		return err
	})
	return out, err
}

// docOf is the document of the ingest of d.
func docOf(d model.Doc) ingest.Doc {
	out := ingest.Doc{Origin: d.Origin, Meta: d.Meta, Atoms: make([]ingest.Atom, len(d.Atoms))}
	for i, a := range d.Atoms {
		out.Atoms[i] = ingest.Atom{Text: a.Text, Vector: a.Vector, Entities: spansOf(a.Entities), Meta: a.Meta}
	}
	return out
}
