package typecmd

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
	"main.go":    "package main\n\nfunc main() {}\n",
	"lib/lib.go": "package lib\n\n// Mem keeps a value.\ntype Mem struct {\n\tv int\n}\n\n// Half is half of it.\ntype Half struct{}\n\n// Store stores.\ntype Store interface{ Get() int }\n\n// Helper helps.\nfunc Helper() {}\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get type prints the declaration and its fields in every output", func(t *testing.T) {
		out := run(t, "get", "type", "Mem")
		assert.Equal(t, "Found type Mem in lib/lib.go:4\n - Content:\n// Mem keeps a value.\ntype Mem struct {\n\tv int\n}\n - Children:\n   * Field: v int\n", out)
		d := decodeJSON[cli.Declaration](t, run(t, "get", "type", "Mem", "-o", "json"))
		assert.Equal(t, "Mem", d.Ref)
		assert.Equal(t, "Mem keeps a value.", d.Descriptor.Text)
		assert.Equal(t, []string{"lib/lib.go:Mem"}, idLines(run(t, "get", "type", "Mem", "-o", "id")))
		assert.NotContains(t, run(t, "get", "type", "Mem", "--no-content"), "Content:")
	})
	t.Run("get type of a function is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "type", "Helper")
		assert.ErrorContains(t, err, "Helper is a function, not a type")
	})
	t.Run("get type of a path hints at get file", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "type", "lib/lib.go")
		assert.ErrorContains(t, err, "get file reads a file by its path")
	})
	t.Run("list type lists the names in every output", func(t *testing.T) {
		assert.Equal(t, "NAME\nHalf\nMem\nStore\n", run(t, "list", "type"))
		assert.Equal(t, []string{"Half", "Mem", "Store"}, decodeJSON[[]string](t, run(t, "list", "type", "-o", "json")))
		assert.Equal(t, []string{"Half", "Mem", "Store"}, idLines(run(t, "list", "type", "-o", "id")))
	})
	t.Run("update type replaces it, also from stdin", func(t *testing.T) {
		out := run(t, "update", "type", "Mem", "--source", "// Mem keeps a value.\ntype Mem struct {\n\tv, w int\n}", "--impact")
		assert.Contains(t, out, "--- Impact Analysis ---\n")
		assert.Contains(t, out, "updated type Mem (lib/lib.go:4)\n")
		assert.Contains(t, p.read(t, "lib/lib.go"), "v, w int")

		stdout, _, err := p.runStdin(t, Resource, "// Half is half of it.\ntype Half struct{ x int }", "update", "type", "Half", "--stdin", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, []string{"lib/lib.go:Half"}, idLines(stdout))
	})
	t.Run("update type without source is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "type", "Mem")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("move type moves it in every output", func(t *testing.T) {
		assert.Equal(t, "moved type Half to lib/lib.go:2 (after line 0)\n", run(t, "move", "type", "Half", "--to", "lib/lib.go", "--after", "0"))
		ch := decodeJSON[map[string]any](t, run(t, "move", "type", "Half", "--to", "main.go", "--after", "1", "-o", "json"))
		assert.Equal(t, map[string]any{"ref": "Half", "to": "main.go", "after": 1.0}, map[string]any{"ref": ch["ref"], "to": ch["to"], "after": ch["after"]})
		assert.Contains(t, p.read(t, "main.go"), "type Half struct{ x int }")
	})
	t.Run("update type with both --source and --stdin is refused", func(t *testing.T) {
		before := p.read(t, "lib/lib.go")
		_, _, err := p.runStdin(t, Resource, "type Mem struct{}", "update", "type", "Mem", "--source", "type Mem struct{}", "--stdin")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "not both")
		assert.Equal(t, before, p.read(t, "lib/lib.go"))
	})
	t.Run("--impact of an unknown ref fails before anything is changed", func(t *testing.T) {
		before := p.read(t, "lib/lib.go")
		for _, args := range [][]string{
			{"update", "type", "lib/lib.go:Nope", "--source", "type Mem struct{}", "--impact"},
			{"delete", "type", "lib/lib.go:Nope", "--impact"},
			{"move", "type", "lib/lib.go:Nope", "--to", "main.go", "--after", "0", "--impact"},
		} {
			_, _, err := p.run(t, Resource, args...)
			assert.ErrorIs(t, err, model.ErrNotFound, args)
		}
		assert.Equal(t, before, p.read(t, "lib/lib.go"))
	})
	t.Run("delete and move of an unknown type are not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "delete", "type", "Nope")
		assert.ErrorIs(t, err, model.ErrNotFound)
		_, _, err = p.run(t, Resource, "move", "type", "Nope", "--to", "main.go", "--after", "0")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("move type to a path outside the project is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "move", "type", "Mem", "--to", filepath.Join(t.TempDir(), "x.go"), "--after", "0")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("every command fails when the store cannot be opened", func(t *testing.T) {
		for _, args := range [][]string{
			{"update", "type", "Mem", "--source", "type Mem struct{}"},
			{"delete", "type", "Mem"},
			{"get", "type", "Mem"},
			{"list", "type"},
			{"move", "type", "Mem", "--to", "main.go", "--after", "0"},
		} {
			_, _, err := p.run(t, Resource, append(args, "--store", "ftp://host/x")...)
			assert.ErrorIs(t, err, store.ErrBadPath, args)
		}
	})
	t.Run("delete type deletes it", func(t *testing.T) {
		assert.Equal(t, "deleted type Half (main.go:3)\n", run(t, "delete", "type", "Half"))
		assert.NotContains(t, p.read(t, "main.go"), "type Half")
	})
}
