// Command ownatoms shows how to use the miner as a library with your own atoms and without any model runner or GPU:
//
//	go run ./example/ownatoms
//
// It (1) opens a Miner on a folder (miner.Open), (2) hands in documents it cut into atoms itself (CreateDoc: stable content hash, scope, origin, metadata;
// idempotent), (3) sets the scope to the level embed (UpdateFolder), indexes, asks which atoms still wait for a vector (ListVector) and hands the vectors in
// (CreateVector; here a fake bag-of-words embedder -- yours is any model), indexes again, (4) asks a question with a question vector it computes (Search: BM25 and the
// vector search, fused), (5) syncs the scope with the documents it still has (UpdateDoc: the hash difference) and (6) asks again.
//
// The miner computes no vector and no entity: what you plug in instead of the fake is whatever produces them (EmbeddingGemma 2 on the model runner is what the coder uses).
// The library itself imports no model. Atoms may also carry their vector with them (model.DocAtom.Vector with model.Doc.VectorSig).
package main

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/core/retr"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store/local"
)

// bowEmbedder is a fake embedder: a hashed bag of words, unit length. It is deterministic and needs no model, so the example runs anywhere. Sig names everything that changes
// its vectors; the library stores it with the vectors and refuses vectors of another one.
type bowEmbedder struct{ dim uint32 }

// Sig names the embedder; vectors of another signature are refused.
func (bowEmbedder) Sig() string { return "example-bow" }

// vec is the unit length bag of words vector of text; a text without words gets
// the first axis.
func (e bowEmbedder) vec(text string) []float32 {
	v := make([]float32, e.dim)
	for _, w := range retr.Tokens(text) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w)) // a hash.Hash never returns an error from Write (package hash)
		v[h.Sum32()%e.dim]++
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

// embed is vec for each of texts.
func (e bowEmbedder) embed(texts []string) [][]float32 {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = e.vec(t)
	}
	return out
}

// source is "your system": two tickets, each cut into atoms by you.
func source() []model.Doc {
	return []model.Doc{
		{Scope: "support", Origin: "tickets/4711", Meta: map[string]string{"title": "Login broken", "url": "https://example.com/4711"}, Atoms: []model.DocAtom{
			{Text: "The login page returns a 500 error after the password reset."},
			{Text: "Workaround: clear the session cookie and sign in again.", Meta: map[string]string{"kind": "workaround"}},
		}},
		{Scope: "support", Origin: "tickets/4712", Meta: map[string]string{"title": "Invoice rounding"}, Atoms: []model.DocAtom{
			{Text: "Invoices are rounded to full cents before the tax is added."},
			{Text: "The export of invoices to the accounting system uses the rounded values."},
		}},
	}
}

// rebuild indexes the project, hands in the vectors the miner waits for and
// indexes again, so the retrieval index holds them. It returns how many
// vectors it had to compute: only the atoms the miner did not hold one for.
func rebuild(ctx context.Context, m *miner.Miner, emb bowEmbedder) (int, error) {
	if _, err := m.Index(ctx, &model.Index{}, nil); err != nil {
		return 0, err
	}
	pend, err := m.ListVector(ctx, model.VectorFilter{Sig: emb.Sig()})
	if err != nil || len(pend) == 0 {
		return 0, err
	}
	vectors := make([]model.Vector, len(pend))
	for i, a := range pend {
		vectors[i] = model.Vector{Hash: a.Hash, Values: emb.vec(a.Text)}
	}
	if _, err := m.CreateVector(ctx, emb.Sig(), vectors); err != nil {
		return 0, err
	}
	_, err = m.Index(ctx, &model.Index{}, nil)
	return len(pend), err
}

// ask searches with q and its vector and prints the two best atoms to w.
func ask(ctx context.Context, w io.Writer, m *miner.Miner, emb bowEmbedder, q string) error {
	// the question vector is the caller's: the miner embeds nothing
	res, err := m.Search(ctx, &model.Search{Mode: model.SearchMeaning, Query: q, K: 2, Vector: emb.vec(q), VectorSig: emb.Sig()})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Q: %s\n", q)
	for _, h := range res.Hits {
		fmt.Fprintf(w, "  %d. [%s] %s   (%s)\n", h.Rank, h.Path, h.Text, h.Why)
	}
	return nil
}

// run is main without the process: dir holds the project folder (a store/local
// store; a store/s3 store works the same way) and the cache, w is the output.
func run(ctx context.Context, dir string, w io.Writer) (err error) {
	st, err := local.New(filepath.Join(dir, "project"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	m, err := miner.Open(ctx, miner.Options{Store: st, CacheDir: filepath.Join(dir, "cache")})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.Close(ctx)) }()
	emb := bowEmbedder{dim: 64}

	// 1. hand the documents in: the first time everything is new, the second time nothing is touched
	added, unchanged, atoms := 0, 0, 0
	for _, d := range source() {
		rep, err := m.CreateDoc(ctx, &d)
		if err != nil {
			return err
		}
		added, unchanged, atoms = added+rep.Added, unchanged+rep.Unchanged, atoms+rep.AtomsNew
	}
	fmt.Fprintf(w, "ingest: %d added, %d unchanged, %d new atom hashes\n", added, unchanged, atoms)
	added, unchanged = 0, 0
	for _, d := range source() {
		rep, err := m.CreateDoc(ctx, &d)
		if err != nil {
			return err
		}
		added, unchanged = added+rep.Added, unchanged+rep.Unchanged
	}
	fmt.Fprintf(w, "ingest again: %d added, %d unchanged\n", added, unchanged)

	// the scope is at level embed: its atoms get vectors
	if _, err := m.UpdateFolder(ctx, &model.Folder{Path: "support", Level: "embed"}); err != nil {
		return err
	}
	n, err := rebuild(ctx, m, emb)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "vectors computed: %d\n", n)
	if err := ask(ctx, w, m, emb, "How are invoices rounded?"); err != nil {
		return err
	}

	// 2. the source changes: ticket 4712 is deleted there. The sync is the hash difference: it takes the document and its atoms back.
	rep, err := m.UpdateDoc(ctx, "support", source()[:1])
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "sync: %d removed, %d atom hashes gone\n", rep.Removed, rep.AtomsGone)
	if n, err = rebuild(ctx, m, emb); err != nil {
		return err
	}
	fmt.Fprintf(w, "vectors computed: %d\n", n)
	return ask(ctx, w, m, emb, "What helps when the login fails?")
}

func main() {
	dir, err := os.MkdirTemp("", "ownatoms")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = run(context.Background(), dir, os.Stdout)
	// removed before os.Exit, which runs no deferred call
	if rmErr := os.RemoveAll(dir); rmErr != nil {
		fmt.Fprintln(os.Stderr, "ownatoms:", rmErr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ownatoms:", err)
		os.Exit(1)
	}
}
