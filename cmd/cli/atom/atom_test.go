package atom

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/index"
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

// files is a project of one source file and one document of two sections.
var files = map[string]string{
	"a.go":          "package main\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n",
	"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n\n## Memory\n\nThe allocator hands out pages.\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("list atom lists the atoms in every output", func(t *testing.T) {
		atoms := decodeJSON[[]cli.Atom](t, run(t, "list", "atom", "-o", "json"))
		require.NotEmpty(t, atoms)
		var paths []string
		for _, a := range atoms {
			assert.NoError(t, cli.CheckHash(a.Hash))
			assert.NotEmpty(t, a.Read)
			paths = append(paths, a.Path)
		}
		assert.Contains(t, paths, "docs/guide.md")

		out := run(t, "list", "atom")
		assert.True(t, strings.HasPrefix(out, fmt.Sprintf("%d atoms\n", len(atoms))), out)
		assert.Contains(t, out, "    The allocator hands out pages.")
		ids := idLines(run(t, "list", "atom", "-o", "id"))
		assert.Len(t, ids, len(atoms))
		assert.Equal(t, atoms[0].Hash, ids[0])
	})
	t.Run("list atom narrows to a prefix and pages", func(t *testing.T) {
		docs := decodeJSON[[]cli.Atom](t, run(t, "list", "atom", "--prefix", "docs", "-o", "json"))
		require.NotEmpty(t, docs)
		for _, a := range docs {
			assert.Equal(t, "docs/guide.md", a.Path)
		}
		assert.Len(t, idLines(run(t, "list", "atom", "--limit", "1", "-o", "id")), 1)
		all := idLines(run(t, "list", "atom", "-o", "id"))
		assert.Equal(t, all[1:], idLines(run(t, "list", "atom", "--after", all[0], "-o", "id")))
	})
	t.Run("list atom of a folder outside the project is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "atom", "--dir", filepath.Join(string(filepath.Separator), "elsewhere"))
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}
