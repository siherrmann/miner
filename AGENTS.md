# Rules for agents working on miner

These rules apply to every change. Check new and changed code against them before finishing.
They are the project's form of the general Go project rules (the `go-project` skill); where this file
is silent, those apply.

## Code

- As simple as possible, simplify before adding. One clean path: no fallbacks, no migration paths,
  no backwards compatibility (not in production yet), no feature flags, no env switches that change
  behaviour, no debug leftovers.
- Structure and README follow [queuer](https://github.com/siherrmann/queuer). Go best practices,
  utmost security. Mirror existing patterns.
- Several paths of one functionality (local and S3 storage) get an interface with one
  implementation per path; each implementation's own tests carry the cases of the interface's
  contract.
- Errors wrapped with `%w`, checked with `errors.Is` / `errors.As`; `context.Context` first and
  passed on; every goroutine has an owner and an end; no locks held across I/O.
- Doc comment on every exported and every non obvious unexported identifier, starting with the name.
  Package doc on every package. Comments say why, not what, and are true.
- The miner runs no model and its module has no model dependency: vectors, entities
  and token rows come in from the application through `core/feed`.

## Go API and CLI

- The root package `miner` is the contract: the `API` interface, implemented by one `*Miner`
  (`var _ API = (*Miner)(nil)`), opened with `miner.Open(ctx, miner.Options{...})` and ended with
  `Close(ctx)`. Every method loads, locks and saves by itself; no caller calls `LoadIndex`, `Lock`
  or `SaveIndex`. The lock is held only for the mutation, never across a callback of the caller.
- Names are `<Verb><Resource>`, the resource singular. Per resource the order is Create, Update,
  Delete, Get, List, then its own verbs (Move, Copy, Revert, ...); the same order in the code, the
  interface, the CLI and the README. A method of `db` or `core/...` that the facade delegates to
  carries the facade's name when it is the same operation: one name for one thing.
- Create and Update take the model object (`model/`) and return it; Delete, Get and the verbs on
  one object take the keys (`ctx, key ...`); List takes its filter (a model filter struct).
  Streaming methods take an `emit` that may be nil and return the final result too.
- The model objects carry validator tags (`github.com/siherrmann/validator`), one tag per action
  (`cre`, `upd`, `del`, ... in `model/validate.go`); a method validates its input in its first
  lines with `model.Validate`. No request structs.
- CLI verb-first: `VERB KIND [KEY] [flags]`. Kinds are singular, the key is the one positional
  argument, everything else a flag. The verbs are in `cmd/cli/verbs.go` (ordered); every resource is a
  package `cmd/cli/<resource>/` with `func Resource(c *cli.CLI) []cli.Command`; `cmd/cli/commands`
  assembles them for `cmd`. Direct verbs only for workflow steps: `index`, `search`,
  `replace`. Every command prints with `-o table|json|id` (`id`: only the keys). The help is
  grouped by verb (cobra groups), sorting off.
- Porting a resource (`cmd/cli/file` is the pattern, the package doc of `cli` says it in full):
  `cmd/cli/<resource>/<resource>.go` with `Resource(c)` returning one `cli.Command` per verb in the
  order above; the key is `Key` (`Path: true` for a project path), every other input a flag
  registered in `Flags` on variables local to `Resource` (fresh per run), a path flag through
  `c.Path`, a required one with `cobra.MarkFlagRequired`. `Run` calls one facade method through
  `c.Miner(ctx)` and returns its result, nil when there is none (the core prints `cli.Done`);
  errors are returned, never printed. A model result is wrapped in a named type of the package
  (`type file model.File`) that adds `Columns`/`Rows` (or `String`) and `Keys`. Tests in the
  package through the real root (`cli.New`, its `Dir`, `cli.Execute`) on a project fixture in a
  temporary folder on `store/local`, with a small helper in the package's test file; every output
  mode; one line in `cmd/cli/commands`.

## Layout

miner is a library and a command line, module `github.com/siherrmann/miner`. [coder](../coder)
imports the root package `miner` (and `model`, `store/...`) and embeds the binary built from
`cmd`, so an import path is part of the contract: moving a package changes coder too.

- root package `miner`: the `API` interface and the `*Miner` facade, `miner<Resource>.go` per
  resource (`minerFile.go`, `minerFolder.go`, ...), each with its test file.
- `cmd/`: the main, thin: it calls `cli.Execute` with `commands.All`.
- `cmd/cli/`: the core of the command line, which talks to the project only through the facade and
  `model/`: `verbs.go` (the ordered verbs and their help groups), `cli.go` (`CLI`: the global
  flags, the store and the `*miner.Miner` of one run, opened once and closed at the end; `Path`
  for path arguments; `Command`; `Print` with `-o`; the diagnostics after a write, on stderr),
  `root.go` (the cobra tree built from the commands, `Execute`). One package per resource
  (`cmd/cli/file`, ...) and `cmd/cli/commands`, which assembles them.
  What two or more resources share lives in the core: the JSON-Lines input readers and the atom
  results (`input.go`, `atom.go`), the declaration, change, caller and name results of the code
  graph (`declaration.go`). The direct verbs are `cmd/cli/index`, `cmd/cli/search`, `cmd/cli/replace`.
- `db/`: the symbol index of a project — parsing, the code graph, mutations, history, blacklist,
  descriptors, seals. Its methods carry the names of the facade's (`CreateFile`, `GetFunction`,
  `ListCaller`, `History.ListChange`, `RevertMarker`).
- `store/`: the one interface for a folder of files, local or S3 (`store.Store`), with one
  implementation per package (`store/local`, `store/s3`), the local cache of files that need a real
  filesystem (`store/cache`) and the cross-process lock in a store (`store/lock`). Every file the
  miner reads or writes, the project's and its own data, goes through a `store.Store`.
- `core/`: the knowledge workspace and its parts, one concern per package:
  - `knowledge`: the workspace (`knowledge.Workspace`): catalog, blobs, journal, seal, pipeline,
    level and head attributes; `HeadDir` is the local folder of modelrunner's memory head.
  - `catalog` (the bbolt catalog), `blob` (content-addressed bytes over a store), `seal` (seal and
    pipeline inheritance).
  - `index` (the one indexing run: scan, symbol index delta, graph, retrieval and recall build),
    `ents` (atoms and entity keys), `graph` (outline structure, mention sets, communities), `retr`
    (retrieval: BM25, vector search, exact channel), `recall` (the curve selection over the token
    rows, on the CPU), `atomread` (the one reader of atoms).
  - `feed` (what only a model computes, handed in: vectors, entities, token rows; the atom export
    of the memory head), `rowstore` (the token-row file format), `ingest` (atoms handed in by the
    application).
  - `system`: the OS specific primitives (`*_unix.go`, `*_windows.go`).
- `parser/`: the grammar engine and its `grammar/*.grammar` files.
- `model/`: the types the parser and the index share, and the model objects and filters of the
  API with their validator tags (`validate.go`: the tags and `Validate`).
- `example/`: compiled by CI, the shortest working library program.
- No `helper`, `util`, `common` package: a function lives next to its callers.

## Tests

- One `<source>_test.go` per source file; fakes and helpers live in the test file of the code they
  serve (a test file without a source file is not allowed, so there is no `testsupport_test.go`).
  There is no test support package: a package's tests carry the few helpers they need.
- One test function per function and method, unexported ones too: `TestFunc`, `TestType_method`
  (receiver with an upper case first letter, method as written).
- Every case is a subtest (`t.Run`); no `assert` outside subtests (`require` for setup is fine).
  testify only, no `t.Error`/`t.Fatal`. Case names say the behaviour. Comments only where something
  is unexpected.
- No `t.Skip`, no env switch that changes what runs: a test runs where it can run, or it does not
  exist. Tests of path handling run on every system: they build the path with `filepath.Join` or
  test the separator the system has.
- I/O behaviour runs on `store/local` (a `t.TempDir()` folder). Only `store/s3` tests against S3:
  a SeaweedFS test container its `TestMain` starts through testcontainers-go; Docker is arranged,
  not skipped.
- Everything untrusted input reaches (source files, grammars, index and history files, delta files,
  catalog records) has a `Fuzz` function checking that nothing panics and sizes stay bounded.
  `make fuzz` fuzzes all of them; a crasher stays in `testdata/fuzz` as a seed.
- Performance work has a `Benchmark` with `b.ReportAllocs()`. A change that does not show in it is
  not made.

## Before finishing

```bash
make check    # gofmt, go vet (also GOOS=linux and GOOS=windows), go test ./...
```
