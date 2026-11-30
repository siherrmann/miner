package index

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/change"
	"github.com/siherrmann/miner/cmd/cli/file"
	"github.com/siherrmann/miner/cmd/cli/function"
	"github.com/siherrmann/miner/cmd/cli/line"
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

// read is the content of the file path of the project.
func (p *project) read(t testing.TB, path string) string {
	t.Helper()
	b, err := p.st.Read(t.Context(), path)
	require.NoError(t, err)
	return string(b)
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

// withResources is the index command with the resources a workflow after it
// runs: file, line, function and change.
func withResources(c *cli.CLI) []cli.Command {
	return slices.Concat(Resource(c), file.Resource(c), line.Resource(c), function.Resource(c), change.Resource(c))
}

// files is the project of the tests.
var files = map[string]string{
	"go.mod":        "module demo\n",
	"main.go":       "package main\n\nfunc main() { Hello() }\n\n// Hello greets.\nfunc Hello() {}\n",
	"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n",
}

func TestResource(t *testing.T) {
	t.Run("index prints the report and its progress on stderr", func(t *testing.T) {
		p := newProject(t, files)
		out, stderr, err := p.run(t, Resource, "index")
		require.NoError(t, err)
		assert.Contains(t, out, "Successfully saved")
		assert.NotContains(t, out, "Indexing", "the progress is not the result")
		assert.Contains(t, stderr, "Indexing ....")
		assert.Contains(t, stderr, "Also honouring .gitignore")
		_, err = p.st.Stat(t.Context(), ".miner/index.gob.index")
		assert.NoError(t, err)
	})
	t.Run("index prints the report as json and the folder as id", func(t *testing.T) {
		p := newProject(t, files)
		out, _, err := p.run(t, Resource, "index", "-o", "json")
		require.NoError(t, err)
		r := decodeJSON[map[string]any](t, out)
		assert.Equal(t, ".", r["folder"])
		assert.Positive(t, r["nodes"])
		assert.Equal(t, true, r["gitignore"])
		assert.Contains(t, r, "report")

		out, stderr, err := p.run(t, Resource, "index", "docs", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, []string{"docs"}, idLines(out))
		assert.Contains(t, stderr, "Indexing docs...")
	})
	t.Run("index takes the flags of the run", func(t *testing.T) {
		p := newProject(t, files)
		out, stderr, err := p.run(t, Resource, "index", "--no-gitignore", "--no-minerignore", "--ignore", "docs", "--rehash", "--exclude-tests", "--no-communities", "-o", "json")
		require.NoError(t, err)
		r := decodeJSON[map[string]any](t, out)
		assert.Equal(t, false, r["gitignore"])
		assert.Equal(t, false, r["minerignore"])
		assert.Contains(t, r["ignored"], "docs")
		assert.NotContains(t, stderr, "Also honouring")
	})
	t.Run("index refuses an unknown pipeline", func(t *testing.T) {
		p := newProject(t, files)
		_, _, err := p.run(t, Resource, "index", "--pipeline", "nope")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("index with --data-dir keeps the miner files there", func(t *testing.T) {
		p := newProject(t, files)
		_, _, err := p.run(t, Resource, "--data-dir", "state", "index")
		require.NoError(t, err)
		_, err = p.st.Stat(t.Context(), "state/index.gob.index")
		assert.NoError(t, err)
		_, err = p.st.Stat(t.Context(), ".miner/index.gob.index")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("a project is indexed, queried and changed through the verbs", func(t *testing.T) {
		p := newProject(t, map[string]string{"a.go": "package main\n\nfunc Hello() {}\n"})
		run := func(args ...string) string {
			t.Helper()
			out, _, err := p.run(t, withResources, args...)
			require.NoError(t, err)
			return out
		}
		assert.Contains(t, run("index"), "Successfully saved")
		assert.Equal(t, []string{"a.go:Hello"}, idLines(run("get", "function", "Hello", "-o", "id")))
		run("create", "file", "b.go", "--content", "package main\n\nfunc Bye() {}\n")
		run("update", "line", "a.go", "--start", "3", "--end", "3", "--content", "func Hi() {}")

		assert.Equal(t, "package main\n\nfunc Bye() {}\n", p.read(t, "b.go"))
		assert.Contains(t, p.read(t, "a.go"), "func Hi() {}")
		for _, path := range []string{".miner/index.gob.index", ".miner/knowledge/catalog.bolt", ".miner/blacklist"} {
			_, err := p.st.Stat(t.Context(), path)
			assert.NoError(t, err, path)
		}
		_, err := p.st.Stat(t.Context(), ".miner/lock")
		assert.ErrorIs(t, err, store.ErrNotFound, "the lock is released")
		assert.Equal(t, []string{"b.go:Bye"}, idLines(run("get", "function", "Bye", "-o", "id")), "the index holds the change")
		assert.Contains(t, run("list", "change"), "b.go", "the history holds the change")
	})
	t.Run("index takes no second folder", func(t *testing.T) {
		p := newProject(t, files)
		_, _, err := p.run(t, Resource, "index", "a", "b")
		assert.ErrorContains(t, err, "accepts at most 1 arg")
	})
}

func TestReport_String(t *testing.T) {
	t.Run("the report reads as its text", func(t *testing.T) {
		assert.Equal(t, "Successfully saved 1 nodes\n", (&report{Text: "Successfully saved 1 nodes\n"}).String())
	})
}

func TestReport_Keys(t *testing.T) {
	t.Run("the key is the folder", func(t *testing.T) {
		assert.Equal(t, []string{"docs"}, (&report{Folder: "docs"}).Keys())
	})
}
