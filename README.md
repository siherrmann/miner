# miner

[![Go Reference](https://pkg.go.dev/badge/github.com/siherrmann/miner.svg)](https://pkg.go.dev/github.com/siherrmann/miner)
[![Go Coverage](https://github.com/siherrmann/miner/wiki/coverage.svg)](https://raw.githack.com/wiki/siherrmann/miner/coverage.html)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://github.com/siherrmann/miner/blob/main/LICENSE)

A code index and knowledge workspace that agents read and change a codebase through. The miner parses a
project into a graph of declarations, calls and imports, carries out every edit through that graph and
records it in a revertible history, and keeps a knowledge workspace beside it (catalog, atoms, BM25,
vector search, curve selection) that applications search by meaning. It runs no model: what only a model
computes is handed in.

## 💡 Goal of this package

An agent that edits a codebase with `cat`, `sed` and `grep` works on text it has to parse again after
every step, and a wrong edit is gone once the next one lands. The miner gives it the codebase as
functions, types, files and folders instead: it reads a function by name, lists who calls it, replaces it
whole, and every change is checked against the blacklist and the seals, written to the files and the
index in the same run and recorded in a history that `revert` takes back.

The same project is a knowledge base: `index` cuts every document into atoms and keeps what the search
needs, and an application hands in what its models computed for those atoms (vectors, entities, token
rows) to search them by meaning. The miner is a Go library first (the root package `miner`, used by
[coder](https://github.com/siherrmann/coder)) and a command line over the same API (`miner-cli`), on a
folder on disk or a prefix of an S3 bucket alike. Grammars for Go, templ, Python, Java, Rust, C/C++,
Metal, JavaScript, TypeScript and Markdown/plain text come with it; more load at runtime.

---

## 🏗️ Architecture

```
  agent / developer                    application (coder)
        |                                 |  vectors, entities, token rows
        v                                 v  (the miner runs no model)
  cmd -> cmd/cli/<resource> -------> miner (API) -> db/ --> core/knowledge (Workspace)
                   cli (core)          symbol index         catalog, blob, seal   stores, attributes
                                        code graph           index                 the indexing run
                                        mutations            ents, graph           derived knowledge
                                        history, seals       retr, atomread        retrieval
                                        blacklist            recall                curve selection
                                        descriptors          feed, rowstore,       what models hand in
                                                             ingest
                                          |                      |
                                          v                      v
                                        parser/ -> model/      store.Store: store/local | store/s3
                                                               (store/cache, store/lock)
```

### Packages

- **`miner`** (root): the contract. The `API` interface, implemented by one `*Miner`, opened with
  `miner.Open` and ended with `Close`; one file per resource (`minerFile.go`, `minerFolder.go`, ...).
  Every method loads, locks and saves by itself.
- **`model`**: the model objects and filters of the API with their validator tags (`validate.go`), the
  types the parser and the index share, the sentinel errors (`model.ErrInvalid`, `model.ErrNotFound`).
- **`db`**: the symbol index of one project: parsing, the code graph, mutations, history, blacklist,
  descriptors, seals.
- **`core/*`**: the knowledge workspace, one concern per package: `knowledge` (the workspace: catalog,
  blobs, journal, attributes), `catalog` (bbolt), `blob`, `seal`, `index` (the one indexing run), `ents`
  and `graph` (atoms, entities, communities), `retr` (BM25, vector search, exact channel), `recall` (the
  curve selection), `atomread`, `feed` and `rowstore` (what models hand in), `ingest` (documents an
  application cut itself), `system` (OS primitives).
- **`store/*`**: `store.Store`, one interface for a folder of files, with `store/local` (a folder on
  disk) and `store/s3` (a key prefix of an S3-compatible bucket), `store/cache` (the local copies of the
  files that need a real file) and `store/lock` (the cross-process lock in a store).
- **`parser`**: the grammar engine and its `grammar/*.grammar` files.
- **`cmd/cli/*`**: the command line: the core `cli` (global flags, the store and the `*miner.Miner` of a run,
  `-o table|json|id`), one package per resource (`cmd/cli/file`, `cmd/cli/function`, ...), the workflow steps
  (`cmd/cli/index`, `cmd/cli/search`, `cmd/cli/replace`) and `cmd/cli/commands`, which assembles them for
  `cmd`.

### Design decisions

**No model in the miner.** The miner cuts documents into atoms, keeps the catalog, the code graph, the
entity graph with its communities, BM25 and the vector index, and answers a search with candidates.
What only a model computes -- the vectors of the atoms and of a question, the entities of running text,
the token rows of the curve selection -- comes in from the application as plain values (`CreateVector`,
`CreateEntity`, `CreateRow`), keyed by the content hash of the atom and the signature of the model. So
the module has no model dependency, any model can feed it, a
model change is detected instead of mixed in (vectors of another signature or width are refused), and an
unchanged atom is never computed twice.

**One `store.Store` for local and S3, with a local cache and the lock in the store.** Every file the
miner reads or writes -- the project's and its own data -- goes through `store.Store`, so a project in a
bucket works exactly like a folder:

- *The data folder* is one folder of the project's store, `.miner/` by default (`--data-dir`,
  `$MINER_DATA_DIR`, `miner.Options.DataDir`). It holds the symbol index (`index.gob.index`,
  `index.mmap.data.<gen>`, `index.delta`), the `lock`, the `blacklist`, the `descriptors` and the
  knowledge workspace `knowledge/` (`catalog.bolt`, the content-addressed `blobs/`, the token rows
  `rows/`, the cloud of the curve selection `recall/`).
- *The cache folder* is always local: what needs a real file -- the memory-mapped index data, the token
  rows and the cloud, the bbolt catalog -- runs on a copy there. By default it is one folder per project
  and data folder below the user cache folder (`miner.DefaultCache`); `--cache-dir` or
  `miner.Options.CacheDir` sets another. It can be deleted at any time.
- *The sync rule* (`store/cache`): a cached file is downloaded when the store's version of it (size and
  modification time on disk, the ETag on S3) differs from the one recorded at the last download or
  upload, so an unchanged file costs one stat. The index is uploaded when it is saved, the catalog when a
  workspace that changed it is closed, the token rows when they are put.
- *The lock* (`store/lock`) is the file `lock` of the data folder, taken with an atomic exclusive create
  (`If-None-Match: *` on S3). It holds an owner and an expiry that the holder renews while it holds it;
  the lock of a crashed holder is taken over after it expired. It needs no process ids, so it works
  across machines sharing one bucket. Writers hold it for the mutation only, so every process that opens
  the project afterwards sees their changes.

**The knowledge workspace and its journal are the history.** There is no second log: every change of a
file is one event of the hash-chained journal of the workspace's catalog, and the content before and
after it is a blob, stored once per hash. `list change` and `get change` read the journal, a marker is a
named point of it, `revert change` undoes the latest change of a file and `revert marker` brings every
file changed since a marker back to how it was there (a file already as it was is left alone). Folders
carry attributes in the same catalog, each change of them journaled too: the **seal** (may its content
change), the **pipeline** (how its files are read: `knowledge`, `code`, `none`) and the **density level**,
which says what `index` derives for the folder, inherited by its subfolders:

| level | derived | needs |
|---|---|---|
| `struct` (default) | catalog, sections (Markdown headings), grammar entities, code edges, co-occurrence, communities, BM25 and the exact channel of the retrieval index | nothing |
| `ents` | + the entities of running text | the entities handed in (`CreateEntity`) |
| `embed` | + the retrieval index holds the folder's atoms, with the vectors handed in | the vectors handed in (`CreateVector`) |

Results hang on the blob hash and on a pipeline version that contains the level: raising a level
computes only what is missing, lowering it retracts what the higher levels derived, and a run that finds
nothing changed does nothing. A folder at `embed` whose vectors are not handed in yet is no error: it is
searched by BM25 alone and the result says `dense: off`.

**Descriptors say what a part is for.** A folder called `core` says nothing about what belongs in it. A
descriptor is the prose that does: for a function or a type it is its doc comment (written in the
comment style of its grammar, through the ordinary edit path, so blacklist-checked and revertible), for
a folder or a file an entry of the descriptor store (`<data dir>/descriptors`), which sits beside the
index because what somebody wrote about a folder cannot be rebuilt from source. A descriptor remembers a
fingerprint of what it described, so `list descriptor --stale` finds the ones that changed since and
`update descriptor PATH --confirm` says "still right"; a path that does not exist yet can be described
as planned. `move` carries descriptors along, `delete` drops them, `get tree` shows the whole project
with them.

**The curve selection is the miner's own and is built during `index`.** Before an agent answers a
question about a project, the coder gives it the passages that fit the question, chosen from every atom.
A model reads every atom once with a head in front (`// <path>`, plus the first line of the declaration
a code chunk starts inside, or the nearest heading of a document), and the hidden state of every token
after one layer is one row. The application hands the rows in (`CreateRow`), and the rows of the
question and of a topic-free background question (`Was steht in diesem Text?`, `CreateBackground`) the
same way. `UpdateRecall` names the signature and the scope; once every atom of the scope has its rows,
`index` builds the point cloud (again when the rows changed) and keeps it in the workspace. `Search` with
the question's rows then selects, on the CPU, the atoms whose rows lie closest. It is an exact port of
the GPU kernels it came from (the same steps, constants and roundings, every sum in the same order), so
the selection is the same bits. The chosen atoms come back as the whole function or type they lie in
(`ListUnit`). The steps, drawn in 2 of the 2560 dimensions with three atoms (`roster.go`, `factory.js`,
`go.mod`) and the question "What agents are there for the factory?":

![Step 1: token rows](assets/overview/01-rows.svg)

![Step 2: centre and normalise](assets/overview/02-center.svg)

![Step 3: shared rows](assets/overview/03-shared.svg)

![Step 4: hubness of every row](assets/overview/04-hubness.svg)

![Step 5: the question](assets/overview/05-question.svg)

![Step 6: similarity corrected for hubness (CSLS)](assets/overview/06-csls.svg)

![Step 7: background subtracted](assets/overview/07-background.svg)

![Step 8: score of every atom](assets/overview/08-unit.svg)

![Step 9: selection and whole units](assets/overview/09-select.svg)

In numbers: the score of a row r is `max over question rows q of (sim(q, r) - (hub(q) + hub(r)) / 2) - background(r)`,
where `hub` is the mean similarity of a row to its 10 nearest rows (cloud rows: among 2048 reference rows
spread over the cloud). An atom scores the mean of its 3 best own rows (rows it shares with other atoms,
like the `// path` head, left out), and the 10 best atoms are the selection. A question does not score
every row: the build groups the rows into clusters with e-means (about 256 rows per cluster), and a
question scores the rows of the clusters closest to it until a fifth of the cloud is covered (at least
65,536 rows, so a small project is scored whole). A question is at most 768 tokens, its end kept.

**Verb + noun everywhere.** One operation has one name: `<Verb><Resource>` in the API (`GetFunction`,
`ListCaller`, `RevertMarker`), the same name in `db` and `core` when they do the same thing, and `VERB KIND
[KEY]` on the command line (`get function AddNode`, `list caller --of AddNode`, `revert marker start`).
Per resource the order is Create, Update, Delete, Get, List, then its own verbs (Move, Copy, Revert), in
the code, the interface, the CLI and this README. Only the workflow steps over the whole project, `index`,
`search` and `replace`, take no kind.

**Validation on the model objects.** Create and Update take a model object and return it; Delete, Get and
the verbs take the keys; List takes a filter struct. The objects carry validator tags
([validator](https://github.com/siherrmann/validator)), one tag per action (`cre`, `upd`, `del`, `lst`),
and every method checks its input in its first lines with `model.Validate`: an invalid input is an error
wrapping `model.ErrInvalid` that names every bad field, before anything is read or locked. There are no
request structs.

---

## 🛠️ Installation

```bash
go get github.com/siherrmann/miner     # the library
make build                             # the command line, ./miner-cli
```

Every dependency is a public Go module; only the tests of `store/s3` need Docker (they start SeaweedFS
in a container).

```bash
make test     # unit tests; the I/O tests run on store/local, store/s3 against its own container
make fuzz     # every fuzz target for FUZZTIME
make check    # gofmt, go vet (darwin, linux, windows), go test ./...
```

The rules for contributors and agents are in [AGENTS.md](AGENTS.md).

---

## 🚀 Getting started

From Go: open a `Miner` on a store, call it, close it.

```go
ctx := context.Background()
dir := "/path/to/project"
st, err := local.New(dir) // or s3.New(ctx, s3.Config{...}): the same from here on
if err != nil {
	log.Fatal(err)
}
defer st.Close()
cache, err := miner.DefaultCache("file://"+dir, "")
if err != nil {
	log.Fatal(err)
}
m, err := miner.Open(ctx, miner.Options{Store: st, CacheDir: cache})
if err != nil {
	log.Fatal(err)
}
defer m.Close(ctx)

if _, err := m.Index(ctx, &model.Index{}, nil); err != nil {
	log.Fatal(err)
}
f, err := m.GetFunction(ctx, "AddNode")
if err != nil {
	log.Fatal(err)
}
fmt.Printf("%s:%d\n%s\n", f.Node.FilePath, f.Node.Line, f.Source)
```

From the command line, in the project folder (the examples of this README run on a checkout of
[graphWriter](https://github.com/siherrmann/graphWriter)):

```bash
miner-cli index
miner-cli create marker start
miner-cli get function AddNode
miner-cli update line graphWriter.go --start 1 --end 1 --content '// Package graphWriter reads and writes graphWriter documents.'
miner-cli list change
miner-cli revert marker start
```

---

## Go package

Every method takes the `context.Context` first. Errors wrap `model.ErrInvalid` (the input failed its
validation) or `model.ErrNotFound`; check them with `errors.Is`. A `Miner` is not safe for concurrent
use: a caller that calls it from several goroutines serializes the calls. Two processes on the same
project are safe: every change takes the lock of the data folder.

A **ref** names a function or type: a bare name (`AddNode`), `Type.method` for a method, or `path:Name`
(`parser/parser.go:Parse`) when the name is declared more than once; an ambiguous bare name is refused
with the refs to retry with, a name that is not there is answered with the names close to it.

### Open and Close

```go
func Open(ctx context.Context, o Options) (*Miner, error)
func DefaultCache(id, dataDir string) (string, error)
func (m *Miner) Close(ctx context.Context) error
func (m *Miner) HeadDir() string
```

- `Options.Store`: the project (`store/local` or `store/s3`); the caller opened it and closes it after
  `Close`. Required.
- `Options.CacheDir`: the local folder of the copies that need a real file; required.
  `DefaultCache("file://<folder>" or "s3://<endpoint>/<bucket>/<root>", dataDir)` names one per project
  below the user cache folder.
- `Options.DataDir` (default `.miner`), `Options.Grammars` (paths of custom `.grammar` files),
  `Options.LockTimeout` (how long a change waits for another holder of the lock, default 60 s).
- Nothing is loaded by `Open`: the first method that needs the index loads it. `HeadDir` is the local
  folder of modelrunner's memory head of the workspace; the miner writes nothing there.

### File

```go
CreateFile(ctx context.Context, f *model.File) (*model.File, error)
UpdateFile(ctx context.Context, f *model.File) (*model.File, error)
DeleteFile(ctx context.Context, path string) error
GetFile(ctx context.Context, path string) (*model.File, error)
ListFile(ctx context.Context, filter model.FileFilter) ([]model.File, error)
MoveFile(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error)
CopyFile(ctx context.Context, src, dst string, opts model.CopyOptions) error
```

- `Path` is a store path (slash separated, relative to the project root); missing parent folders are
  created.
- `CreateFile`: `Path` and `Content`; an existing file is refused unless `Force` (what was there stays in
  the history).
- `UpdateFile`: `Path` and `Content`, written exactly as given; or `Seal` (`sealed`, `open`, `inherit`)
  with an empty `Content` to change the file's seal instead.
- `GetFile` fills `Content`, `Size` and `Describable` (the file can carry a descriptor).
- `ListFile`: `Folder` ("" = root), `Recursive`; without `All` the files the index leaves out
  (`.gitignore`, `.minerignore`, the default skipped folders) are left out here too.
- `MoveFile` returns the files whose references it rewrote (`MoveOptions.UpdateRefs`); `Force` replaces
  an existing destination, revertibly.

### Folder

```go
CreateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error)
UpdateFolder(ctx context.Context, f *model.Folder) (*model.Folder, error)
DeleteFolder(ctx context.Context, path string) error
GetFolder(ctx context.Context, path string, opts model.FolderOptions) (*model.Folder, error)
ListFolder(ctx context.Context, filter model.FolderFilter) ([]model.Folder, error)
MoveFolder(ctx context.Context, src, dst string, opts model.MoveOptions) ([]string, error)
CopyFolder(ctx context.Context, src, dst string, opts model.CopyOptions) error
```

- `UpdateFolder` changes the attributes `f` sets, at least one: `Seal` (`sealed`, `open`, `inherit`),
  `Level` (`struct`, `ents`, `embed`, `inherit`), `Pipeline` (`knowledge`, `code`, `none`, `inherit`),
  `Head` (`on`, `off`, `inherit`). `""` leaves one as it is, `inherit` drops the folder's own value. A
  level or a pipeline takes effect with the next `Index`. `""` or `.` is the root; the scope of
  documents handed in with `CreateDoc` is a folder too.
- `GetFolder` fills the entries (folders first, with their item counts) and the own and effective
  attributes; `FolderOptions.Recursive` gives the tree, noise folders (`node_modules`, `.git`, ...)
  listed but not descended into unless `All`.
- `ListFolder` lists the folders the workspace knows (`Root`; `Own`: only those with an attribute of
  their own).

### Line

```go
CreateLine(ctx context.Context, l *model.Line) (*model.Line, error)
UpdateLine(ctx context.Context, l *model.Line) (*model.Line, error)
DeleteLine(ctx context.Context, path string, start, end int) error
```

- Lines are 1-based and inclusive. `CreateLine` inserts `Text` after line `After` (0 = at the top);
  `UpdateLine` replaces `Start`..`End` (`End >= Start`) with `Text`. A trailing newline of `Text` ends
  its last line and adds no empty one.

### Function

```go
UpdateFunction(ctx context.Context, f *model.Function) (*model.Function, error)
DeleteFunction(ctx context.Context, ref string) (*model.Node, error)
GetFunction(ctx context.Context, ref string) (*model.Function, error)
ListFunction(ctx context.Context) ([]string, error)
MoveFunction(ctx context.Context, ref, file string, after int) (*model.Function, error)
```

- `UpdateFunction`: `Ref` and `Source`, the whole function with its doc comment; it returns `f` with
  `Node`, the declaration as it was. A function is created with `CreateLine` or `CreateFile`.
- `GetFunction` fills `Source` and `Node` (file, lines, doc comment lines, signature, children).
- `MoveFunction` moves it with its doc comment into `file` (which must exist) after line `after`.

### Type

```go
UpdateType(ctx context.Context, t *model.Type) (*model.Type, error)
DeleteType(ctx context.Context, ref string) (*model.Node, error)
GetType(ctx context.Context, ref string) (*model.Type, error)
ListType(ctx context.Context) ([]string, error)
MoveType(ctx context.Context, ref, file string, after int) (*model.Type, error)
ListMethod(ctx context.Context, typeRef string) (*model.MethodList, error)
```

- As for functions. `ListMethod` matches methods by the bare name of their receiver; when
  `MethodList.Locations` holds more than one file, the type is declared in several.

### Caller and Callee

```go
ListCaller(ctx context.Context, ref string) (*model.CallerList, error)
ListCallee(ctx context.Context, ref string) (*model.CalleeList, error)
```

- `ListCaller` lists every function that calls `ref`, each once, with where it is: its blast radius.
  `Locations` holds more than one file when the name is declared in several; for an interface method
  `Interface` and `Implementors` say which types the call may reach.
- `ListCallee` lists what `ref` calls; a callee outside the project has a `Qualifier` and no place.

### Implementation

```go
GetImplementation(ctx context.Context, iface, typeName string) (*model.Implementation, error)
ListImplementation(ctx context.Context, iface string) (*model.Implementation, error)
```

- Matched by method name: `GetImplementation` lists the `Missing` methods, `ListImplementation` the
  `Types` that fulfill the interface.

### Import and Importer

```go
ListImport(ctx context.Context, file string) ([]model.Import, error)
ListImporter(ctx context.Context, pkg string) ([]model.Importer, error)
```

- `ListImporter` takes the package path or its last elements (`model` matches `.../graphWriter/model`).

### Symbol

```go
ListSymbol(ctx context.Context, file string) ([]model.Symbol, error)
```

- The top-level declarations of the file in source order, each with its lines and doc comment.

### Name

```go
ListName(ctx context.Context, filter model.NameFilter) ([]string, error)
```

- `Kind` (`func`, `type`, `variable`, `import`, `indexed`, `file`, `dir`) narrows the names; `Like`
  lists the declared names close to it instead, closest first; `Limit` caps the list (0 = all).

### Variable and Usage

```go
ListVariable(ctx context.Context, filter model.VariableFilter) ([]*model.Node, error)
ListUsage(ctx context.Context, variable, scope string) ([]int, error)
```

- `ListVariable`: `Name` (required), `Scope` (only those of one function). `ListUsage` returns the lines
  of the function `scope` that use the variable.

### Comment

```go
UpdateComment(ctx context.Context, c *model.Comment) (*model.Comment, error)
DeleteComment(ctx context.Context, scope string, opts model.CommentOptions) (*model.CommentsDeleted, error)
```

- `UpdateComment` writes the doc comment of `Ref` in the comment style of its language (`Text`, comment
  markers optional). With `Batch`, `Ref` is a file and `Text` holds one `Name: text` per declaration;
  the result lists `Done` and `NotFound`.
- `DeleteComment` deletes the comments of a function, type, file or folder (`DocOnly`: only doc
  comments); directives to a tool (`//go:build`, `nolint`, shebangs) are kept.

### Descriptor

```go
CreateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error)
UpdateDescriptor(ctx context.Context, d *model.Descriptor) (*model.Descriptor, error)
DeleteDescriptor(ctx context.Context, ref string) (int, error)
GetDescriptor(ctx context.Context, ref string) (*model.Descriptor, error)
ListDescriptor(ctx context.Context, filter model.DescriptorFilter) ([]model.Descriptor, error)
```

- `Path` is a folder, a file or a ref. `CreateDescriptor` records `Text` for a path without one: stored
  for a folder or a file, the doc comment for a symbol, `planned` (of the `Kind` `dir`, `file`, `func`,
  `type`) for one that does not exist.
- `UpdateDescriptor` rewords it with `Text`, or with `Confirm` (and no `Text`) keeps it after the path
  changed.
- `Status` is `ok`, `stale`, `planned` or `missing`; `Source` is `comment` or `store`.
  `DescriptorFilter` narrows by `Root`, `Kinds` and `Statuses`.
- `DeleteDescriptor` forgets stored descriptors (of a folder everything below it too) and returns how
  many; a doc comment stays (`DeleteComment`).

### Marker

```go
CreateMarker(ctx context.Context, mk *model.Marker) (*model.Marker, error)
DeleteMarker(ctx context.Context, name string) error
GetMarker(ctx context.Context, name string) (*model.Marker, error)
ListMarker(ctx context.Context) ([]model.Marker, error)
RevertMarker(ctx context.Context, name string) ([]string, error)
```

- `Name` must not start with a digit (a number is a sequence number). Marking an existing name moves it.
- `GetMarker` and `RevertMarker` take a marker or a sequence number. `RevertMarker` returns the files it
  changed; `DeleteMarker` leaves the changes since alone.

### Change

```go
GetChange(ctx context.Context, seq int64) (*model.Change, error)
ListChange(ctx context.Context, filter model.ChangeFilter) ([]model.Change, error)
RevertChange(ctx context.Context, seq int64) (string, error)
```

- A `Change` holds the op (`create`, `update`, `delete`, `move`), the paths and the content before and
  after. `ChangeFilter.Path` lists the changes of one file, `After` those after a sequence number (a
  marker's `Seq`).
- `RevertChange` undoes only the latest change of its file, and is itself recorded; for anything older
  use `RevertMarker`.

### Graph and Tree

```go
GetGraph(ctx context.Context, filter model.GraphFilter) (gwmodel.Graph, error)
GetTree(ctx context.Context, filter model.TreeFilter) (gwmodel.Graph, error)
```

- `GetGraph` draws one `Level` around `Root`: `dir` (the folders inside it), `file` (the files inside it)
  or `symbol` (the symbols of a file, or one symbol's callers and callees for `file:Name`), sized and
  connected by calls. The result is a [graphWriter](https://github.com/siherrmann/graphWriter) graph.
- `GetTree` is the folder tree below `Root` with every descriptor, `Depth` folder levels deep (0 = what
  sits in `Root`, negative = all), `Symbols` adds each file's declarations.

### Blacklist

```go
GetBlacklist(ctx context.Context, path string) (*model.Blacklist, error)
ListBlacklist(ctx context.Context) (*model.BlacklistPatterns, error)
```

- `GetBlacklist` says whether a path is protected and by which pattern. The patterns are regular
  expressions, one per line of `<data dir>/blacklist`.

### Status

```go
GetStatus(ctx context.Context) (*model.Status, error)
```

- `Indexed` and `Head`, the sequence number of the latest change (0: none).

### Diagnostic

```go
ListDiagnostic(ctx context.Context) ([]model.Diagnostic, error)
```

- The problems the grammar found in the files this `Miner`'s changes wrote since the last call. A change
  writes what it is given; these say that it does not parse cleanly.

### Recall

```go
UpdateRecall(ctx context.Context, r *model.Recall) (*model.Recall, error)
GetRecall(ctx context.Context) (*model.Recall, error)
```

- `UpdateRecall`: `Sig` (required, the model and layer of the rows) and `Scope` (a `RowFilter`:
  `Prefix`, `NoTests`, `SkipExt`, `SkipPrefix`). The next `Index` builds the cloud once every atom of
  the scope has rows and the background rows are in.
- `GetRecall` fills `Atoms`, `MissingRows`, `MissingBackground` (then `Background` is the question the
  model reads), `Built` and `Current`.

### Background

```go
CreateBackground(ctx context.Context, b *model.Background) (*model.Background, error)
GetBackground(ctx context.Context, sig string) (*model.Background, error)
```

- `Sig`, `Tokens` and `Rows` (`len(Tokens)` rows of the width of the atoms' rows, flat, the first token
  dropped); rows stored before are replaced.

### Row

```go
CreateRow(ctx context.Context, sig string, rows []model.Row) (int, error)
ListRow(ctx context.Context, filter model.RowFilter) ([]model.RowAtom, error)
OpenRow(ctx context.Context, filter model.RowFilter) (*feed.RowView, error)
```

- `ListRow` with `Pending` (and `Sig`) lists the atoms without rows, each with the `Head` it is read
  under; `RowAtom.Read()` is the exact text the model reads.
- `CreateRow`: one `model.Row` per atom: `Hash`, `Head` (when a hash is listed under several heads),
  `Tokens` and `Rows` (`len(Tokens)` x D floats, flat, one width D for the signature).
- `OpenRow` maps the rows of the scope for reading; atoms without rows are a `*feed.MissingRowsError`.

### Vector

```go
CreateVector(ctx context.Context, sig string, vectors []model.Vector) (int, error)
DeleteVector(ctx context.Context, filter model.VectorFilter) (int, error)
GetVector(ctx context.Context) (*model.VectorInfo, error)
ListVector(ctx context.Context, filter model.VectorFilter) ([]model.Atom, error)
```

- `ListVector` (`Sig` required) lists the atoms of folders at level `embed` that have no vector yet,
  `Text` being what the embedder reads.
- `CreateVector`: the first vectors name the signature and the width of the workspace; vectors of
  another signature or width are refused (`feed.ErrSigChanged`). The next `Index` puts them into the
  retrieval index.
- `DeleteVector` keeps the hashes of `Keep`; a nil `Keep` drops every vector and the signature.

### Entity

```go
CreateEntity(ctx context.Context, sig string, entities []model.Entity) (int, error)
UpdateEntity(ctx context.Context, sig string) error
GetEntity(ctx context.Context) (string, error)
ListEntity(ctx context.Context, filter model.EntityFilter) ([]model.Atom, error)
```

- `UpdateEntity` names the extractor whose entities the graph build uses (`""`: the grammar entities
  only). `ListEntity` (`Sig` required) lists the atoms it has not read; `CreateEntity` takes per atom the
  `Spans` (byte offsets into the atom's `Text`, a label, a score); no span is an answer too.

### Atom and Unit

```go
ListAtom(ctx context.Context, filter model.AtomFilter) ([]model.Atom, error)
ListUnit(ctx context.Context, filter model.UnitFilter) ([]model.Unit, error)
```

- `ListAtom` lists the atoms of the catalog, each content hash once, in path order (`Prefix`,
  `HeadOnly`; `After` and `Limit` page). `ListUnit` turns atoms (`Hashes` with their `Paths`) into what
  a reader is shown: the declaration they lie in, or the atom itself.

### Doc

```go
CreateDoc(ctx context.Context, d *model.Doc) (*ingest.Report, error)
UpdateDoc(ctx context.Context, scope string, docs []model.Doc) (*ingest.Report, error)
ListDoc(ctx context.Context, scope string) ([]string, error)
```

- Documents an application cut into atoms itself: `Scope` (a folder of the workspace, created on first
  use), `Origin` (the document's identity in your system, `tickets/4711`), `Atoms`, `Meta`. An unchanged
  document is not touched; `UpdateDoc` makes the scope hold exactly `docs`. Atoms may carry a `Vector`
  or `Entities`, then with `VectorSig` / `EntitySig`. See [docs/library.md](docs/library.md).

### Index, Search and Replace

```go
Index(ctx context.Context, idx *model.Index, emit func(line string)) (*IndexReport, error)
Search(ctx context.Context, s *model.Search) (*model.SearchResult, error)
Replace(ctx context.Context, r *model.Replace) (*model.Replace, error)
```

- `Index` brings everything derived from `Folder` ("" = root) up to date, incrementally; `emit` (may be
  nil) gets the lines of what is indexed, the report is the result. The default ignores (dependency and
  build folders, `.gitignore`, `.minerignore`, the test-file conventions of every language) are turned
  off with `NoDefaultIgnore`, `NoGitignore`, `NoMinerignore`; `Ignore` and `Exclude` add more.
- `Search` has four modes (`Mode`): `meaning` (`Query`, with `Vector` and `VectorSig` BM25 and the vector
  search fused, without them BM25 alone; `Dense` says which), `code` (`Query` grep-style: `Regex`,
  `IgnoreCase`, `WholeWord`, `Context`, `Limit`), `file` (files by a part of the path, an extension or a
  glob) and `rows` (`Tokens` and `Rows` of the question: the curve selection). `K` is the atoms returned
  (default 10).
- `Replace` replaces the literal `Search` with `With` in every indexed file, every change recorded;
  without `All` a replace across more than a handful of files, or of one place inside a declaration, is
  refused and changes nothing. Protected and sealed files are skipped and reported.

---

# 🖥️ CLI

## Installation

```bash
make build                                         # ./miner-cli, the same as:
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o miner-cli ./cmd
```

coder runs the same command line as `go tool miner`, so the hints in its output name commands that way.

## Usage

```
miner-cli VERB KIND [KEY] [flags]      # get function AddNode, create file a.go --content x, revert change 3
miner-cli index|search|replace [ARG]   # the workflow steps over the whole project
```

The kind is singular, the key is the one positional argument (a path, a ref, a name, a sequence
number), everything else is a flag. The project is the working directory, or `--store`. A path argument
is relative to the project root; an absolute path is accepted only inside the project folder.

## Available commands

| kind | create | update | delete | get | list | more |
|---|---|---|---|---|---|---|
| `file` | x | x | x | x | x | move, copy |
| `folder` | x | x | x | x | x | move, copy |
| `line` | x | x | x | | | |
| `function` | | x | x | x | x | move |
| `type` | | x | x | x | x | move |
| `method` | | | | | x | |
| `caller` | | | | | x | |
| `callee` | | | | | x | |
| `implementation` | | | | x | x | |
| `import` | | | | | x | |
| `importer` | | | | | x | |
| `symbol` | | | | | x | |
| `name` | | | | | x | |
| `variable` | | | | | x | |
| `usage` | | | | | x | |
| `comment` | | x | x | | | |
| `descriptor` | x | x | x | x | x | |
| `marker` | x | | x | x | x | revert |
| `change` | | | | x | x | revert |
| `graph` | | | | x | | |
| `tree` | | | | x | | |
| `blacklist` | | | | x | x | |
| `status` | | | | x | | |
| `recall` | | x | | x | | |
| `background` | x | | | x | | |
| `row` | x | | | | x | |
| `vector` | x | | x | x | x | |
| `entity` | x | x | | x | x | |
| `atom` | | | | | x | |

The direct verbs, the workflow steps:

- **`index [FOLDER]`**: brings the catalog, the symbol index, the entity graph, the retrieval index and the
  cloud of the curve selection up to date, incrementally. The progress goes to stderr, the report is the
  result.
- **`search [QUERY]`**: by meaning (default: BM25, with `--vector-file` and `--vector-sig` the vector search
  too), `--code` (grep-style: `--regex`, `-i`, `--word`, `-C`), `--file` (files by name, extension or glob)
  or `--rows q.json` (the curve selection, `--k`).
- **`replace SEARCH --with TEXT`**: the literal text in every indexed file (`--all` for a large one).

## Global flags

- `-o, --output table|json|id`: every command prints a table (or text), JSON, or only its keys, one per
  line (a path, a ref, a sequence number), for piping into the next command.
- `--store s3://<bucket>/<prefix>` with `--s3-endpoint`, `--s3-region`, `--s3-path-style`: a project in an
  S3-compatible bucket. Credentials come only from the standard AWS chain (`AWS_ACCESS_KEY_ID` /
  `AWS_SECRET_ACCESS_KEY`, `AWS_PROFILE`, SSO, an instance role), never from a flag.
- `--data-dir` (or `$MINER_DATA_DIR`): the data folder in the project, default `.miner`.
- `--cache-dir`: the local cache folder, default one per project below the user cache folder.
- `--grammars`: paths of custom `.grammar` files.

```bash
export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...
miner-cli --store s3://my-bucket/projects/gw --s3-endpoint http://127.0.0.1:8333 --s3-path-style index
miner-cli --store s3://my-bucket/projects/gw --s3-endpoint http://127.0.0.1:8333 --s3-path-style get function AddNode
```

## Examples

The files a model exchanges with the miner live outside the project, in `$W`
(`W=$(mktemp -d)`); `my-embedder` and `my-model` stand for your models.

Reading the code:

```bash
miner-cli get status
miner-cli get folder parser
miner-cli list file --folder model -r -o id
miner-cli get type Lexer
miner-cli list symbol --file graphWriter.go
miner-cli list caller --of NewLexer
miner-cli list callee --of Write
miner-cli list import --file graphWriter.go
miner-cli list importer --package model
miner-cli search dashIfEmpty --code
miner-cli search 'func .*Text' --code --regex -C 1
miner-cli search .md --file
miner-cli get graph --level file --root parser
miner-cli get tree --depth 1
miner-cli list type -o id | xargs -n1 miner-cli list method -o id --type
```

A code change with a marker and its revert:

```bash
miner-cli create marker before-change
miner-cli update function NewGraph --stdin <<'EOF'
// NewGraph returns an empty graph with the given title and no subtitle.
func NewGraph(title string) *model.Graph {
	return &model.Graph{Title: title}
}
EOF
miner-cli create file docs/notes.md --content '# Notes'
miner-cli move file docs/notes.md --to docs/design.md
miner-cli copy folder docs --to docs-old
miner-cli delete folder docs-old
miner-cli update descriptor parser --text 'Turns a graphWriter document into tokens, then into a model.Graph.'
miner-cli list descriptor --status missing --kind dir
miner-cli list change --since before-change --diff
miner-cli list change -o id | tail -1 | xargs miner-cli get change
miner-cli list change -o id | tail -1 | xargs miner-cli revert change
miner-cli replace dashIfEmpty --with dashForEmpty --all
miner-cli revert marker before-change
```

Search by meaning, with the vectors of your embedder:

```bash
miner-cli update folder . --level embed
miner-cli index
miner-cli list vector --pending --sig my-embedder -o json > $W/pending.json
my-embedder < $W/pending.json > $W/vectors.jsonl     # one {"hash": "...", "vector": [...]} per line
miner-cli create vector --sig my-embedder --from $W/vectors.jsonl
miner-cli index
my-embedder --question 'how does the parser read attributes' > $W/q.json
miner-cli search 'how does the parser read attributes' --vector-file $W/q.json --vector-sig my-embedder --k 3
```

The curve selection, with the token rows of your model:

```bash
miner-cli update recall --sig 'my-model|layer=14' --no-tests --skip-ext .yml
miner-cli list row --pending -o json > $W/atoms.json
my-model < $W/atoms.json > $W/rows.jsonl             # one {"hash", "head", "tokens", "rows"} per line
miner-cli create row --from $W/rows.jsonl
miner-cli get recall
my-model --question 'Was steht in diesem Text?' > $W/background.json
miner-cli create background --from $W/background.json
miner-cli index
my-model --question 'How does the lexer split an attribute list?' > $W/question.json
miner-cli search --rows $W/question.json --k 5
```

## Help

```bash
miner-cli --help               # the verbs, grouped
miner-cli get --help           # the kinds of a verb
miner-cli get function --help  # one command, its flags and examples
```

---

# ⭐ Features

- Grammar-based parsing of Go, templ, Python, Java, Rust, C/C++, Metal, JavaScript, TypeScript and
  Markdown/plain text; custom grammars at runtime (`--grammars`, `Options.Grammars`).
- Functions, types, methods, fields, variables, callers, callees, imports, importers and interface
  implementations by name; an ambiguous name is refused with the refs to retry with, a near miss answered
  with the names close to it.
- Every change (files, folders, lines, functions, types, comments, descriptors, replace) checked against
  the blacklist and the seals, written to the files and the index in the same run, and recorded in a
  hash-chained history with markers, `revert change` and `revert marker`.
- An incremental index: only changed files are hashed and re-parsed, a change goes to a small delta file.
- Descriptors of folders, files, functions and types with staleness tracking and planned parts; the
  project as a tree or an architecture graph.
- A knowledge workspace per project: atoms, BM25, vector search, entity graph with communities, the
  curve selection over token rows, and documents an application cut itself.
- One store interface for a folder on disk and a prefix of an S3 bucket, with a local cache and a lock
  that works across machines.
- `-o table|json|id` on every command; JSON-Lines input for vectors, entities and token rows.

## Limitations

- The miner runs no model: without vectors handed in, the search by meaning is BM25 (and the exact
  channel) only; the command line hands in vectors, token rows and entities, it computes none.
- Parsing is grammar based, not a compiler: names are resolved by the grammars' rules, not by type
  checking, so a call to a name declared in several places is approximate. A struct field whose type
  starts with punctuation (`[]T`, `*T`) is not listed as a field.
- One writer at a time: changes serialize on the cross-process lock of the data folder.
- The curve selection runs on the CPU: its build (during `index`, once the configured signature's rows
  are complete and only when they changed) took 2 min 16 s for 408k rows and 3 min 32 s for 624k rows of
  width 2560 on an M2 Pro, and grows to about half an hour for 2.8M rows; a search with a 768-token
  question takes seconds.
- Entities of running text come only from an extractor the application runs (`create entity`,
  `CreateEntity`); without one, the level `ents` derives nothing beyond `struct`.
- `revert change` undoes only the latest change of a file; anything older goes back with `revert marker`.

The security model -- confinement, atomic writes, the lock, the blacklist, seals and the history -- is
in [SECURITY.md](SECURITY.md).
