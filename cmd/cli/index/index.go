// Package index is the index verb of the command line, the first workflow
// step: index [FOLDER] brings everything derived from the folder up to date.
package index

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// long is the help text of index.
const long = "The one indexing command. The miner runs no model: index derives everything that needs none and " +
	"reports which atoms still wait for a vector or for entities. The coder runs the same index in process " +
	"(miner.Index), computes the open vectors and entities with the model runner, hands them in " +
	"(miner.CreateVector, miner.CreateEntity) and runs the index again.\n\n" +
	"The folder (default the project root) is walked and hashed once; the catalog and the symbol index " +
	"(`get function`, `list caller`, ...) are reconciled with it, and the knowledge layers are derived up to " +
	"the density level of each folder (set with `update folder PATH --level`, or by an application with " +
	"miner.UpdateFolder -- the coder sets embed for every project; default struct):\n\n" +
	"  struct  catalog, grammar entities, code edges, co-occurrence, communities, BM25 and exact channel of the retrieval index\n" +
	"  ents    + entities of running text, as far as they were handed in\n" +
	"  embed   + the retrieval index holds the folder's atoms; their vectors are the ones handed in\n\n" +
	"Every result hangs on the blob hash and the pipeline version, which contains the level: a higher level " +
	"takes in only what is missing, a lower level retracts what the higher ones derived, and a run that finds " +
	"nothing changed does nothing. Each document is parsed once.\n\n" +
	"Four things are skipped by default. A built-in list of dependency caches, build output and tooling " +
	"folders -- an index that swallows node_modules makes every minified name a legitimate answer to \"where " +
	"is X defined\". The repository's own \".gitignore\", which is where a .env or a credentials file is " +
	"already declared not to be source. Every supported language's own test-file convention (a Go _test.go, " +
	"a Python test_*.py, a JS/TS *.test.ts/*.spec.ts, a JUnit FooTest.java, ...), so a test calling into the " +
	"code it tests doesn't look like a real dependency in the symbol index (the knowledge layers do read test " +
	"files: they document behaviour; --exclude-tests leaves them out). And anything named with --ignore or " +
	"matched by --exclude.\n\n" +
	"Turn any of the four off with --no-default-ignores, --no-gitignore, or --no-minerignore -- and a project " +
	"can extend or override the test-file defaults the same way it already can the folder list, by adding its " +
	"own .minerignore (gitignore syntax, including \"!pattern\" negation) at the indexed root.\n\n" +
	"The progress lines go to stderr, the report is the result (-o id: the folder)."

// Resource is the index command.
func Resource(c *cli.CLI) []cli.Command {
	var idx model.Index
	return []cli.Command{
		{
			Verb: cli.Index, Key: "folder", KeyOptional: true, Path: true,
			Short:   "Bring everything derived from a folder up to date (incremental): catalog, symbol index, entity graph, retrieval index",
			Long:    long,
			Example: "  " + cli.Self + " index\n  " + cli.Self + " index docs --data-dir .cache/data-docs --no-default-ignores",
			Flags: func(f *pflag.FlagSet) {
				f.StringSliceVar(&idx.Ignore, "ignore", nil, "folder names not to descend into, added to the defaults (repeatable, or comma-separated)")
				f.BoolVar(&idx.NoDefaultIgnore, "no-default-ignores", false, "drop the built-in folder skip list and the default test-file patterns, so --ignore/--exclude are the whole of it")
				f.BoolVar(&idx.NoGitignore, "no-gitignore", false, "do not honour the repository's .gitignore")
				f.StringSliceVar(&idx.Exclude, "exclude", nil, "file glob patterns (gitignore syntax) not to index, added to the default test-file patterns (repeatable, or comma-separated)")
				f.BoolVar(&idx.NoMinerignore, "no-minerignore", false, "do not honour the project's .minerignore")
				f.StringVar(&idx.Pipeline, "pipeline", "", "pipeline for folders that set none: knowledge, code or none (default: the root's, else code)")
				f.BoolVar(&idx.Rehash, "rehash", false, "rehash every file regardless of size and mtime")
				f.BoolVar(&idx.ExcludeTests, "exclude-tests", false, "do not read test files into the catalog either (by default the knowledge layers read them)")
				f.BoolVar(&idx.NoCommunities, "no-communities", false, "stop after counters and the co-occurrence segment")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				idx.Folder = key
				// The progress goes to stderr, so stdout stays the one result.
				r, err := m.Index(ctx, &idx, func(line string) { fmt.Fprintln(c.Err, line) })
				return (*report)(r), err
			},
		},
	}
}

// report is what one index run did, as index prints it.
type report miner.IndexReport

// String is the report of the run for a reader.
func (r *report) String() string { return r.Text }

// Keys is the folder indexed.
func (r *report) Keys() []string { return []string{r.Folder} }
