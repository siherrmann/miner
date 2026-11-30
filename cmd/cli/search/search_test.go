package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/background"
	"github.com/siherrmann/miner/cmd/cli/folder"
	"github.com/siherrmann/miner/cmd/cli/index"
	"github.com/siherrmann/miner/cmd/cli/recall"
	"github.com/siherrmann/miner/cmd/cli/row"
	"github.com/siherrmann/miner/cmd/cli/vector"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

// project is a project fixture in a temporary folder on store/local, with a
// cache folder of its own, never the user's.
type project struct {
	dir, cache string
	st         store.Store
}

// newProject is a project that holds files (path -> content).
func newProject(t testing.TB, files map[string]string) *project {
	t.Helper()
	p := &project{dir: t.TempDir(), cache: t.TempDir()}
	st, err := local.New(p.dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	p.st = st
	for path, content := range files {
		require.NoError(t, st.Write(t.Context(), path, []byte(content)))
	}
	return p
}

// runStdin runs the command line args with the commands of res on the
// project, the real root built anew, and returns what it printed and its
// error.
func (p *project) runStdin(t testing.TB, res func(*cli.CLI) []cli.Command, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	c := cli.New(strings.NewReader(stdin), &out, &errOut)
	c.Dir = p.dir
	err := cli.Execute(t.Context(), c, res(c), append([]string{"--cache-dir", p.cache}, args...))
	return out.String(), errOut.String(), err
}

// run is runStdin without standard input.
func (p *project) run(t testing.TB, res func(*cli.CLI) []cli.Command, args ...string) (string, string, error) {
	t.Helper()
	return p.runStdin(t, res, "", args...)
}

// decodeJSON decodes out, what a run printed with -o json, into a T.
func decodeJSON[T any](t testing.TB, out string) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal([]byte(out), &v), out)
	return v
}

// idLines are the keys a run printed with -o id, one per line.
func idLines(out string) []string {
	out = strings.TrimSuffix(out, "\n")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// files is the project of the tests.
var files = map[string]string{
	"go.mod":        "module demo\n",
	"main.go":       "package main\n\nfunc main() { Helper() }\n\n// Helper helps.\nfunc Helper() int { return 1 }\n",
	"lib/lib.go":    "package lib\n\nfunc Other() { println(\"Helper\") }\n",
	"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n\n## Memory\n\nThe allocator hands out pages.\n",
}

// withSteps is the search command with the commands that set a project up
// for it: index, the density level (update folder --level), the curve
// selection (recall, row, background) and the vectors.
func withSteps(c *cli.CLI) []cli.Command {
	return slices.Concat(Resource(c), index.Resource(c), folder.Resource(c), recall.Resource(c), row.Resource(c), background.Resource(c), vector.Resource(c))
}

// write writes content to a file of its own outside the project and returns
// its path: the model's files never lie in the project, or the next index
// would read them.
func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestResource(t *testing.T) {
	p := newProject(t, files)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, withSteps, args...)
		require.NoError(t, err)
		return out
	}
	// The meaning search needs the retrieval index: the project at level embed.
	run(t, "update", "folder", ".", "--level", "embed")
	run(t, "index")

	t.Run("search by meaning is the default and prints the atoms in every output", func(t *testing.T) {
		out := run(t, "search", "scheduler")
		assert.Contains(t, out, "question: scheduler\n")
		assert.Contains(t, out, "(meaning, dense: off (BM25 alone))")
		assert.Contains(t, out, "docs/guide.md:")
		assert.Contains(t, out, "    | ")
		assert.Equal(t, out, run(t, "search", "scheduler", "--meaning"))

		r := decodeJSON[model.SearchResult](t, run(t, "search", "scheduler", "--k", "1", "-o", "json"))
		assert.Equal(t, model.SearchMeaning, r.Mode)
		require.Len(t, r.Hits, 1)
		assert.Equal(t, "docs/guide.md", r.Hits[0].Path)
		assert.False(t, r.Dense)
		assert.Equal(t, []string{fmt.Sprintf("docs/guide.md:%d", r.Hits[0].Line)}, idLines(run(t, "search", "scheduler", "--k", "1", "-o", "id")))
	})
	t.Run("search by meaning cuts the text to --excerpt", func(t *testing.T) {
		assert.Contains(t, run(t, "search", "scheduler", "--excerpt", "3"), " ...")
	})
	t.Run("search --code finds the text of the code in every output", func(t *testing.T) {
		out := run(t, "search", "Helper", "--code")
		assert.Contains(t, out, "Found 4 occurrences of 'Helper':\n")
		assert.Contains(t, out, " - main.go:6: func Helper() int { return 1 }\n")

		r := decodeJSON[model.SearchResult](t, run(t, "search", "helper", "--code", "-i", "--word", "-o", "json"))
		assert.Equal(t, model.SearchCode, r.Mode)
		assert.Equal(t, 4, r.Total)
		assert.Contains(t, idLines(run(t, "search", "func Helper", "--code", "-o", "id")), "main.go:6")
	})
	t.Run("search --code with --limit says how to see the rest", func(t *testing.T) {
		out := run(t, "search", "Helper", "--code", "--limit", "1")
		assert.Contains(t, out, "[3 more matches not shown.")
		assert.Equal(t, 1, strings.Count(out, " - "))
	})
	t.Run("search --code shows the lines around a match", func(t *testing.T) {
		out := run(t, "search", "func Helper", "--code", "-C", "1")
		assert.Contains(t, out, "     // Helper helps.\n - main.go:6:")
	})
	t.Run("search --code takes a regular expression", func(t *testing.T) {
		assert.Contains(t, run(t, "search", "func .*Other", "--code", "--regex"), " - lib/lib.go:3:")
	})
	t.Run("search --file finds files by name in every output", func(t *testing.T) {
		assert.Equal(t, "Found 1 file matching '.md':\n - docs/guide.md  (77 B)\n", run(t, "search", ".md", "--file"))
		r := decodeJSON[model.SearchResult](t, run(t, "search", ".go", "--file", "-o", "json"))
		assert.Equal(t, model.SearchFile, r.Mode)
		assert.Equal(t, 2, r.Total)
		assert.Equal(t, []string{"lib.go"}, idLines(run(t, "search", ".go", "--file", "--root", "lib", "-o", "id")))
		assert.Contains(t, run(t, "search", "nothing-like-this", "--file"), "No file matches 'nothing-like-this'.")
	})
	t.Run("search --rows without a configured signature says how to configure one", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "search", "--rows", write(t, `{"tokens": [1, 2], "rows": [0.1, 1, 0.1, 0.1, 0.1, 1, 0.1, 0.1]}`))
		assert.ErrorIs(t, err, model.ErrNotFound)
		assert.ErrorContains(t, err, "update recall --sig SIGNATURE")
	})
	t.Run("search --vector-file before any vector is handed in is BM25 alone", func(t *testing.T) {
		assert.Contains(t, run(t, "search", "scheduler", "--vector-file", write(t, `[1, 0.1, 0.1, 0.1]`), "--vector-sig", "toy"), "dense: off (BM25 alone)")
	})
	t.Run("a project is searched by its token rows from the command line alone", func(t *testing.T) {
		p := newProject(t, map[string]string{
			"a.go":          "package main\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n",
			"docs/guide.md": files["docs/guide.md"],
		})
		run := func(args ...string) string {
			t.Helper()
			out, _, err := p.run(t, withSteps, args...)
			require.NoError(t, err)
			return out
		}
		run("index")
		run("update", "recall", "--sig", "toy", "--no-tests")

		pending := decodeJSON[[]struct {
			Hash string `json:"hash"`
			Read string `json:"read"`
		}](t, run("list", "row", "--pending", "-o", "json"))
		require.Len(t, pending, 3)
		var lines strings.Builder
		for i, a := range pending {
			require.NotEmpty(t, a.Read)
			row := []float32{0.1, 0.1, 0.1, 0.1}
			row[i] = 1
			raw, err := json.Marshal(map[string]any{"hash": a.Hash, "tokens": []int32{1, 2}, "rows": append(append([]float32{}, row...), row...)})
			require.NoError(t, err)
			lines.Write(append(raw, '\n'))
		}
		run("create", "row", "--from", write(t, lines.String()))
		run("create", "background", "--from", write(t, `{"tokens": [7], "rows": [0.5, 0.5, 0.5, 0.5]}`))
		state := decodeJSON[model.Recall](t, run("get", "recall", "-o", "json"))
		assert.Zero(t, state.MissingRows)
		assert.False(t, state.MissingBackground)
		assert.False(t, state.Built)

		assert.Contains(t, run("index"), "recall cloud: 6 rows of 3 units, width 4")
		assert.True(t, decodeJSON[model.Recall](t, run("get", "recall", "-o", "json")).Current)

		q := write(t, `{"tokens": [1, 2], "rows": [0.1, 1, 0.1, 0.1, 0.1, 1, 0.1, 0.1]}`)
		found := decodeJSON[model.SearchResult](t, run("search", "--rows", q, "--k", "1", "-o", "json"))
		require.Len(t, found.Hits, 1)
		assert.Contains(t, pending[1].Read, found.Hits[0].Text, "the question's rows point at the second atom's")
		assert.Contains(t, run("search", "--rows", q, "--k", "1"), "1 atoms (rows of toy)")
		assert.Equal(t, "toy", found.Sig)
		assert.Equal(t, []string{found.Hits[0].Hash}, idLines(run("search", "--rows", q, "--k", "1", "-o", "id")))
	})
	t.Run("a project gets its vectors from the command line alone", func(t *testing.T) {
		p := newProject(t, map[string]string{"docs/guide.md": files["docs/guide.md"]})
		run := func(args ...string) string {
			t.Helper()
			out, _, err := p.run(t, withSteps, args...)
			require.NoError(t, err)
			return out
		}
		run("index")
		assert.Empty(t, decodeJSON[[]json.RawMessage](t, run("list", "vector", "--pending", "--sig", "toy", "-o", "json")), "at level struct no atom waits for a vector")
		run("update", "folder", ".", "--level", "embed")
		run("index")

		pending := decodeJSON[[]struct {
			Hash string `json:"hash"`
		}](t, run("list", "vector", "--pending", "--sig", "toy", "-o", "json"))
		require.NotEmpty(t, pending)
		var lines strings.Builder
		for i, a := range pending {
			v := []float32{0.1, 0.1, 0.1, 0.1}
			v[i%4] = 1
			raw, err := json.Marshal(map[string]any{"hash": a.Hash, "vector": v})
			require.NoError(t, err)
			lines.Write(append(raw, '\n'))
		}
		run("create", "vector", "--sig", "toy", "--from", write(t, lines.String()))
		run("index")

		out := run("search", "scheduler", "--vector-file", write(t, `[1, 0.1, 0.1, 0.1]`), "--vector-sig", "toy")
		assert.Contains(t, out, "dense: on")
		assert.NotContains(t, out, "dense: off")
	})
	t.Run("search refuses flags of another mode", func(t *testing.T) {
		for _, args := range [][]string{
			{"search"},
			{"search", "x", "--code", "--file"},
			{"search", "x", "--meaning", "--code"},
			{"search", "x", "--limit", "3"},
			{"search", "x", "--file", "--k", "3"},
			{"search", "x", "--code", "--root", "lib"},
			{"search", "x", "--rows", "q.json"},
			{"search", "--rows", "q.json", "--code"},
			{"search", "x", "--vector-sig", "toy"},
			{"search", "x", "--vector-file", "q.json"},
		} {
			_, _, err := p.run(t, Resource, args...)
			assert.ErrorIs(t, err, model.ErrInvalid, args)
		}
	})
}

// flagSet is a flag set with the search flags searchOf asks about, args
// parsed into it.
func flagSet(t *testing.T, args ...string) *pflag.FlagSet {
	t.Helper()
	f := pflag.NewFlagSet("search", pflag.ContinueOnError)
	for _, n := range []string{"meaning", "code", "file", "regex", "ignore-case", "word"} {
		f.Bool(n, false, "")
	}
	for _, n := range []string{"vector-file", "vector-sig", "root", "rows"} {
		f.String(n, "", "")
	}
	for _, n := range []string{"k", "excerpt", "context", "limit"} {
		f.Int(n, 0, "")
	}
	require.NoError(t, f.Parse(args))
	return f
}

func TestSearchOf(t *testing.T) {
	t.Run("no mode flag is the meaning search", func(t *testing.T) {
		s, err := searchOf(flagSet(t, "--k", "3"), "q", false, false, false, "")
		require.NoError(t, err)
		assert.Equal(t, &model.Search{Mode: model.SearchMeaning, Query: "q"}, s)
	})
	t.Run("--code and --file pick their mode", func(t *testing.T) {
		s, err := searchOf(flagSet(t, "--code", "--limit", "2"), "q", false, true, false, "")
		require.NoError(t, err)
		assert.Equal(t, &model.Search{Mode: model.SearchCode, Query: "q"}, s)
		s, err = searchOf(flagSet(t, "--file", "--root", "lib"), "q", false, false, true, "")
		require.NoError(t, err)
		assert.Equal(t, &model.Search{Mode: model.SearchFile, Query: "q"}, s)
	})
	t.Run("--rows is the rows search without a query", func(t *testing.T) {
		s, err := searchOf(flagSet(t, "--rows", "q.json", "--k", "2"), "", false, false, false, "q.json")
		require.NoError(t, err)
		assert.Equal(t, &model.Search{Mode: model.SearchRows}, s)
	})
	t.Run("a flag of another mode names itself", func(t *testing.T) {
		_, err := searchOf(flagSet(t, "--file", "--regex"), "q", false, false, true, "")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "--regex does nothing with --file")
		_, err = searchOf(flagSet(t, "--code", "--vector-sig", "s"), "q", false, true, false, "")
		assert.ErrorContains(t, err, "--vector-sig is a knowledge-search flag")
		_, err = searchOf(flagSet(t, "--word"), "q", false, false, false, "")
		assert.ErrorContains(t, err, "belong to the code search: add --code")
	})
	t.Run("a search without a query is refused", func(t *testing.T) {
		_, err := searchOf(flagSet(t), "", false, false, false, "")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestInputOf(t *testing.T) {
	t.Run("the rows file fills the token rows", func(t *testing.T) {
		s := &model.Search{Mode: model.SearchRows}
		require.NoError(t, inputOf(s, write(t, `{"tokens": [1], "rows": [0.5, 0.5]}`), "", ""))
		assert.Equal(t, []int32{1}, s.Tokens)
		assert.Equal(t, []float32{0.5, 0.5}, s.Rows)
	})
	t.Run("the vector file fills the vector and its signature", func(t *testing.T) {
		s := &model.Search{}
		require.NoError(t, inputOf(s, "", write(t, `[1, 2]`), "toy"))
		assert.Equal(t, []float32{1, 2}, s.Vector)
		assert.Equal(t, "toy", s.VectorSig)
	})
	t.Run("a vector needs its signature and the signature a vector", func(t *testing.T) {
		assert.ErrorIs(t, inputOf(&model.Search{}, "", write(t, `[1]`), ""), model.ErrInvalid)
		assert.ErrorIs(t, inputOf(&model.Search{}, "", "", "toy"), model.ErrInvalid)
	})
	t.Run("an empty vector is refused", func(t *testing.T) {
		assert.ErrorContains(t, inputOf(&model.Search{}, "", write(t, `[]`), "toy"), "the vector is empty")
	})
	t.Run("nothing to read changes nothing", func(t *testing.T) {
		s := &model.Search{Query: "q"}
		require.NoError(t, inputOf(s, "", "", ""))
		assert.Equal(t, &model.Search{Query: "q"}, s)
	})
}

func TestReadJSON(t *testing.T) {
	t.Run("a file of the wanted form is decoded", func(t *testing.T) {
		var v []float32
		require.NoError(t, readJSON(write(t, `[1]`), &v, "numbers"))
		assert.Equal(t, []float32{1}, v)
	})
	t.Run("a file of another form says what is wanted", func(t *testing.T) {
		var v []float32
		err := readJSON(write(t, `{}`), &v, "a JSON array of numbers")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "want a JSON array of numbers")
	})
	t.Run("a missing file is an error", func(t *testing.T) {
		var v []float32
		assert.ErrorIs(t, readJSON(filepath.Join(t.TempDir(), "none"), &v, ""), os.ErrNotExist)
	})
}

func TestFound_String(t *testing.T) {
	t.Run("a meaning search says the question and whether the vector search ran", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{Mode: model.SearchMeaning, Dense: true, Hits: []model.Hit{{Rank: 1, Path: "a.md", Line: 3, Heading: "Guide", Score: 0.5, Why: []string{"bm25"}, Text: "text"}}}, query: "q"}
		assert.Equal(t, "question: q\n1 atoms (meaning, dense: on)\n\n#1 a.md:3 - Guide  score 0.5000  [bm25]\n    | text\n", f.String())
	})
	t.Run("a rows search lists its atoms", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{Mode: model.SearchRows, Sig: "toy", Hits: []model.Hit{{Rank: 1, Path: "a.md", Line: 1, Test: true, Text: "t"}}}}
		assert.Equal(t, "1 atoms (rows of toy)\n\n#1 a.md:1 (test)  score 0.0000\n    | t\n", f.String())
	})
	t.Run("a code search lists the lines with their context", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{Mode: model.SearchCode, Total: 2, Lines: []model.LineHit{{Path: "a.go", Line: 2, Text: "x", Before: []string{"b"}, After: []string{"a"}}}}, query: "x", limit: 1}
		assert.Equal(t, "Found 2 occurrences of 'x':\n     b\n - a.go:2: x\n     a\n[1 more matches not shown. Narrow the search with a longer text or --word, or show more with --limit 2]\n", f.String())
	})
	t.Run("a file search lists the files with their size", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{Mode: model.SearchFile, Total: 3, Files: []model.Entry{{Path: "a.md", Size: 2048}}}, query: ".md", limit: 1}
		assert.Equal(t, "Found 3 files matching '.md':\n - a.md  (2.0 KB)\n[2 more files not shown. Narrow the pattern, or show more with --limit 3]\n", f.String())
	})
	t.Run("a file search without a match says what to try", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{Mode: model.SearchFile}, query: "x"}
		assert.Contains(t, f.String(), "No file matches 'x'.")
	})
}

func TestFound_hits(t *testing.T) {
	t.Run("every atom is written with its place and its cut text", func(t *testing.T) {
		var b strings.Builder
		(&found{SearchResult: model.SearchResult{Hits: []model.Hit{{Rank: 2, Path: "a.md", Line: 1, Text: "abcdef"}}}, excerpt: 3}).hits(&b)
		assert.Equal(t, "\n#2 a.md:1  score 0.0000\n    | abc ...\n", b.String())
	})
}

func TestFound_Keys(t *testing.T) {
	t.Run("the keys are the places, an atom's hash when it has one", func(t *testing.T) {
		f := &found{SearchResult: model.SearchResult{
			Hits:  []model.Hit{{Path: "a.md", Line: 3}, {Hash: "h1", Path: "b.md"}},
			Lines: []model.LineHit{{Path: "a.go", Line: 2}},
			Files: []model.Entry{{Path: "c.md"}},
		}}
		assert.Equal(t, []string{"a.md:3", "h1", "a.go:2", "c.md"}, f.Keys())
	})
}

func TestExcerptOf(t *testing.T) {
	t.Run("a long text is cut at n characters", func(t *testing.T) {
		assert.Equal(t, "äb ...", excerptOf("äb cd", 3))
	})
	t.Run("a short text and n 0 keep it whole", func(t *testing.T) {
		assert.Equal(t, "abc", excerptOf("abc", 3))
		assert.Equal(t, "abcdef", excerptOf("abcdef", 0))
	})
}

func TestIndent(t *testing.T) {
	t.Run("every line is quoted", func(t *testing.T) {
		assert.Equal(t, "    | a\n    | b", indent("a\nb\n"))
	})
}

func TestHumanSize(t *testing.T) {
	t.Run("sizes read like ls -lh", func(t *testing.T) {
		assert.Equal(t, "12 B", humanSize(12))
		assert.Equal(t, "1.5 KB", humanSize(1536))
		assert.Equal(t, "2.0 MB", humanSize(2<<20))
	})
}
