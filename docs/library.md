# The knowledge library: your atoms, your vectors, no model

The miner is a Go library, and the whole module runs **no model**: it imports neither the model runner
(`modelrunner`) nor the gpuer math engine. The miner stores and searches knowledge: it cuts
documents into atoms, keeps the catalog, the code nodes of the language definitions, the entity graph
with its communities, the BM25 postings and the vector index, and answers a search with candidates. What
only a model can compute -- the **vectors** of the atoms and of the question, the **entities** of running
text, the **token rows** of the curve selection -- comes **from outside**, as plain values, through the
methods of the `Miner` (the root package `miner`).

```
   your program / the coder                                    miner (this module, no model)
        |                                                             |
        |  ListVector / ListEntity / ListRow  <-----------------------|   atoms (hash, text, place) still open
        |  [your embedder, your extractor: any model]                 |
        |  CreateVector / CreateEntity / CreateRow  ----------------->|   stored by atom hash + signature of the model
        |  Index  --------------------------------------------------->|   the retrieval index takes them in
        |  Search(question, question vector)  ----------------------->|   candidates
```

The coder (`coder/core/retrieval`) is that program for the model runner: it computes the open vectors
with EmbeddingGemma 2, embeds the question, and chooses the passages of a turn by the curve selection. You
can write your own.

## Opening a Miner

```go
st, _ := local.New(projectDir)                                   // or s3.New(ctx, s3.Config{...}): the same from here on
m, _ := miner.Open(ctx, miner.Options{Store: st, CacheDir: cacheDir}) // catalog and index cached in cacheDir, everything else in the store
defer m.Close(ctx)
```

Every method loads, locks and saves by itself; the lock is held only for the change, never across a
call of yours. `miner.DefaultCache` names a cache folder per project below the user cache folder.

## Handing in what a model computed

```go
m.UpdateFolder(ctx, &model.Folder{Path: "docs", Level: "embed"}) // the folder's atoms get vectors
m.Index(ctx, &model.Index{}, nil)                                 // applies the level, reports what is open

open, _ := m.ListVector(ctx, model.VectorFilter{Sig: "my-embedder-v1"}) // atoms of folders at level embed without a vector
vectors := make([]model.Vector, len(open))
for i, a := range open {
	vectors[i] = model.Vector{Hash: a.Hash, Values: yourEmbedder.Doc(a.Text)} // YOUR model, in YOUR process
}
m.CreateVector(ctx, "my-embedder-v1", vectors) // fp16 on disk, keyed by atom hash
m.Index(ctx, &model.Index{}, nil)              // the retrieval index takes them in

m.UpdateEntity(ctx, "my-extractor-v1")                                 // the extractor the graph build uses
pend, _ := m.ListEntity(ctx, model.EntityFilter{Sig: "my-extractor-v1"}) // Text = what the extractor reads
m.CreateEntity(ctx, "my-extractor-v1", []model.Entity{{Hash: pend[0].Hash, Spans: []model.Span{{Start: 4, End: 11, Label: "person", Score: 0.9}}}})
```

* **Incremental, by content**: vectors and entities hang on the **hash of the atom text**. An atom that
  is in many documents, or comes back after a change, is computed once. A second run over an unchanged
  folder asks for nothing; a changed document costs only its new atoms. `ListVector` and `ListEntity`
  return exactly the missing ones.
* **The signature is the cache key**: it names everything that changes the model's answers (model,
  prefixes, labels, threshold). The first `CreateVector` names the signature and the width of the
  workspace; vectors of another signature or width are **refused** (`feed.ErrSigChanged`), `ListVector`
  with another signature fails the same way. A model change is detected, never mixed in: `DeleteVector`
  with a nil `Keep` drops the stored vectors and the signature, then every atom is pending again.
  Entities are cached per signature (`UpdateEntity` switches the extractor; the next `Index` takes the
  entities of that signature, so only atoms it has none for are pending).
* **Levels**: `UpdateFolder` with `Level` (`struct`, `ents`, `embed`, `inherit`) says what a folder
  should carry. `struct` needs no model; `ents` takes entities in; at `embed` the retrieval index holds
  the folder's atoms with their vectors. A folder at `embed` whose vectors are not handed in is **not an
  error**: it is searched by BM25 alone, `Index` reports the open count, and nothing falls back silently.
* **Token rows**: the curve selection works the same way: `UpdateRecall` names the signature and the
  scope, `ListRow` with `Pending` lists the atoms with the exact text the model reads (`RowAtom.Read()`),
  `CreateRow` and `CreateBackground` take the rows, and `Index` builds the cloud once nothing is missing.

## Putting your own atoms in: `CreateDoc`

```go
rep, _ := m.CreateDoc(ctx, &model.Doc{
	Scope:  "support",      // a collection: the folder support/ of the workspace
	Origin: "tickets/4711", // identity of the source in YOUR system
	Meta:   map[string]string{"title": "Login broken", "url": "https://..."},
	Atoms: []model.DocAtom{
		{Text: "The login page returns a 500 error after the password reset."},                  // vector later, through ListVector
		{Text: "Workaround: clear the session cookie.", Meta: map[string]string{"kind": "workaround"}}, // or with the atom: Vector, and Doc.VectorSig
	},
})
m.UpdateFolder(ctx, &model.Folder{Path: "support", Level: "embed"})
rep, _ = m.UpdateDoc(ctx, "support", currentDocsOfYourSystem) // hash difference: new and changed in, vanished out
origins, _ := m.ListDoc(ctx, "support")
```

* **Stable content hash**: the hash of an atom is the first 16 bytes of SHA-256 of its text (line breaks
  and tabs read as spaces, trimmed), hex. Equal texts have equal hashes in every document and every run;
  it is the identity the vectors, the entities and the memory head know the atom by.
* **Scope / origin / metadata**: the scope is a folder of the workspace (pipeline `knowledge`, created on
  first use, so `UpdateFolder` sets its level), the origin is the document inside the scope, `Meta` is a
  free `map[string]string` on the document and on every atom.
* **Idempotent**: the same documents again touch nothing (`Report.Unchanged`); a changed atom or changed
  metadata replaces the document; `Report.AtomsNew` / `AtomsGone` are the hash difference.
  **Removable**: `UpdateDoc` with the set you still have.
* **What is stored**: the document as `<scope>/<origin>.md` in the workspace (atoms joined by blank
  lines: every atom is a byte range of a blob, a hit is shown byte for byte) and its mention set, the
  same way the folder index stores what it cuts. `Index` cuts atoms from the project's files with the
  grammars; `CreateDoc` is the road for atoms somebody else cut. The next `Index` counts them into the
  graph and the retrieval index.

A runnable program with a fake bag-of-words embedder (no GPU, no model): `go run ./example/ownatoms`
(`example/ownatoms/main.go`, tested by `main_test.go`). It hands in two tickets, sets their scope to
`embed`, hands in the vectors the miner asks for, indexes, asks with a question vector, syncs a deletion,
asks again (nothing is computed twice).

## Searching: `Search`

```go
res, _ := m.Search(ctx, &model.Search{Mode: model.SearchMeaning, Query: "How is the KV cache sized?", K: 10, Vector: qv, VectorSig: "my-embedder-v1"})
// res.Hits: rank, path, line, text byte for byte, score, why ("bm25 #3", "vec #1"); res.Dense == false when there was no vector (BM25 alone)
```

BM25 on the question text and the flat vector search on the question vector are fused with equal
weights (RRF k=60). The vector search is plain CPU code (a dot product per vector over all cores, no
device). No `Vector` gives BM25 alone and `Dense == false`; a vector of another signature or width than
the index's is an error. The other modes: `model.SearchCode` (the text of the code, grep-style),
`model.SearchFile` (files by name) and `model.SearchRows` (the curve selection on the question's
`Tokens` and `Rows`).

```
miner-cli search "question"                                                     # BM25 alone
miner-cli search "question" --vector-file q.json --vector-sig my-embedder-v1   # with your question vector (JSON array of numbers)
miner-cli search "pattern" --code [--regex] [-i] [--word] [-C n]               # the files of the symbol index
```

Choosing among the candidates by a decoding model's attention is the model runner's job
(`modelrunner/knowledge/selector`); an application connects it: the first candidates go in, the chosen
atoms come out.

## The memory (modelrunner) side: also by plain values

The memory's text store defines its own contract in plain values, `models.SourceAtom` (hash, text, scope,
origin, seq, meta) and `brain.Endless.SyncAtoms(scopes, want)`. `modelrunner` imports the miner nowhere
(`TestDepguardNoMiner`); the adapter is the application's (no application feeds the text store from the
miner today). The memory head (the atoms as places of the decoding model) is the same: the miner exports
the atoms of the folders with the head flag (`ListAtom` with `HeadOnly`, set with `UpdateFolder` and
`Head: "on"`); the coder's head step hands them to `modelrunner/knowledge/headsync`, which writes the
head store in `Miner.HeadDir()`.
