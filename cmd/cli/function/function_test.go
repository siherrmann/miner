package function

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/index"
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

// index indexes the project with index, the way a user does.
func (p *project) index(t testing.TB) *project {
	t.Helper()
	_, _, err := p.run(t, index.Resource, "index")
	require.NoError(t, err)
	return p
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

// files is the project of the tests.
var files = map[string]string{
	"go.mod":     "module demo\n",
	"main.go":    "package main\n\nimport \"demo/lib\"\n\nfunc main() { lib.Helper() }\n",
	"lib/lib.go": "package lib\n\n// Helper helps.\nfunc Helper() int {\n\tcount := 1\n\treturn count\n}\n\n// Other is another one.\nfunc Other() {}\n\n// Mem is a type.\ntype Mem struct{}\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get function prints the declaration in every output", func(t *testing.T) {
		out := run(t, "get", "function", "Helper")
		assert.Equal(t, "Found func Helper in lib/lib.go:4\n - Signature: ( ) int\n - Content:\n// Helper helps.\nfunc Helper() int {\n\tcount := 1\n\treturn count\n}\n - Children:\n   * variable: count\n", out)

		d := decodeJSON[cli.Declaration](t, run(t, "get", "function", "Helper", "-o", "json"))
		assert.Equal(t, "Helper", d.Ref)
		assert.Equal(t, "// Helper helps.\nfunc Helper() int {\n\tcount := 1\n\treturn count\n}", d.Source)
		assert.Equal(t, "lib/lib.go", d.Node.FilePath)
		assert.Equal(t, &model.Descriptor{Path: "lib/lib.go:Helper", Kind: "func", Text: "Helper helps.", Status: "ok", Source: "comment"}, d.Descriptor)
		assert.Equal(t, []string{"lib/lib.go:Helper"}, idLines(run(t, "get", "function", "Helper", "-o", "id")))
	})
	t.Run("get function --no-content shows the descriptor and the comment lines instead", func(t *testing.T) {
		out := run(t, "get", "function", "lib/lib.go:Helper", "--no-content")
		assert.Contains(t, out, " - Descriptor (ok):\n   Helper helps.\n - Docstring Lines: 3-3\n")
		assert.NotContains(t, out, "Content:")
	})
	t.Run("get function of a path hints at get file", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "function", "lib/lib.go")
		assert.ErrorContains(t, err, "get file reads a file by its path")
	})
	t.Run("get function of a type is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "function", "Mem")
		assert.ErrorContains(t, err, "Mem is a type, not a function")
	})
	t.Run("list function lists the names in every output", func(t *testing.T) {
		assert.Equal(t, "NAME\nHelper\nOther\nmain\n", run(t, "list", "function"))
		assert.Equal(t, []string{"Helper", "Other", "main"}, decodeJSON[[]string](t, run(t, "list", "function", "-o", "json")))
		assert.Equal(t, []string{"Helper", "Other", "main"}, idLines(run(t, "list", "function", "-o", "id")))
	})
	t.Run("update function replaces it and --impact lists the callers first", func(t *testing.T) {
		out := run(t, "update", "function", "Helper", "--source", "// Helper helps.\nfunc Helper() int { return 2 }", "--impact")
		assert.Equal(t, "--- Impact Analysis ---\nTarget: func Helper (lib/lib.go:4)\nFound 1 callers for Helper:\n - main (main.go:5)\n-----------------------\nupdated function Helper (lib/lib.go:4)\n", out)
		assert.Contains(t, p.read(t, "lib/lib.go"), "func Helper() int { return 2 }")
	})
	t.Run("update function reads the source from stdin", func(t *testing.T) {
		out, _, err := p.runStdin(t, Resource, "// Other is another one.\nfunc Other() { _ = 1 }", "update", "function", "Other", "--stdin", "-o", "json")
		require.NoError(t, err)
		ch := decodeJSON[map[string]any](t, out)
		assert.Equal(t, "Other", ch["ref"])
		assert.NotContains(t, ch, "impact", "no impact without --impact")
		assert.Contains(t, p.read(t, "lib/lib.go"), "func Other() { _ = 1 }")
	})
	t.Run("update function without source is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "function", "Other")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("move function moves it and prints where to", func(t *testing.T) {
		out := run(t, "move", "function", "Other", "--to", "main.go", "--after", "1")
		assert.Equal(t, "moved function Other to main.go:3 (after line 1)\n", out)
		assert.Contains(t, p.read(t, "main.go"), "func Other() { _ = 1 }")
		assert.Equal(t, []string{"main.go:Other"}, idLines(run(t, "move", "function", "Other", "--to", "main.go", "--after", "0", "-o", "id")))
	})
	t.Run("move function without --after is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "move", "function", "Other", "--to", "main.go")
		assert.ErrorContains(t, err, `"after" not set`)
	})
	t.Run("update function with both --source and --stdin is refused", func(t *testing.T) {
		before := p.read(t, "lib/lib.go")
		_, _, err := p.runStdin(t, Resource, "func Helper() {}", "update", "function", "Helper", "--source", "func Helper() {}", "--stdin")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "not both")
		assert.Equal(t, before, p.read(t, "lib/lib.go"))
	})
	t.Run("--impact of an unknown ref fails before anything is changed", func(t *testing.T) {
		before := p.read(t, "lib/lib.go")
		for _, args := range [][]string{
			{"update", "function", "lib/lib.go:Nope", "--source", "func Helper() {}", "--impact"},
			{"delete", "function", "lib/lib.go:Nope", "--impact"},
			{"move", "function", "lib/lib.go:Nope", "--to", "main.go", "--after", "0", "--impact"},
		} {
			_, _, err := p.run(t, Resource, args...)
			assert.ErrorIs(t, err, model.ErrNotFound, args)
		}
		assert.Equal(t, before, p.read(t, "lib/lib.go"))
	})
	t.Run("delete and move of an unknown function are not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "delete", "function", "Nope")
		assert.ErrorIs(t, err, model.ErrNotFound)
		_, _, err = p.run(t, Resource, "move", "function", "Nope", "--to", "main.go", "--after", "0")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("move function to a path outside the project is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "move", "function", "Helper", "--to", filepath.Join(t.TempDir(), "x.go"), "--after", "0")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("every command fails when the store cannot be opened", func(t *testing.T) {
		for _, args := range [][]string{
			{"update", "function", "Helper", "--source", "func Helper() {}"},
			{"delete", "function", "Helper"},
			{"get", "function", "Helper"},
			{"list", "function"},
			{"move", "function", "Helper", "--to", "main.go", "--after", "0"},
		} {
			_, _, err := p.run(t, Resource, append(args, "--store", "ftp://host/x")...)
			assert.ErrorIs(t, err, store.ErrBadPath, args)
		}
	})
	t.Run("delete function deletes it in every output", func(t *testing.T) {
		ch := decodeJSON[map[string]any](t, run(t, "delete", "function", "main.go:Other", "-o", "json"))
		assert.Equal(t, "main.go:Other", ch["ref"])
		assert.NotContains(t, p.read(t, "main.go"), "func Other")
		assert.Equal(t, "deleted function Helper (lib/lib.go:4)\n", run(t, "delete", "function", "Helper"))
		assert.NotContains(t, p.read(t, "lib/lib.go"), "func Helper")
	})
}
