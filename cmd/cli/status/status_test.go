package status

import (
	"bytes"
	"encoding/json"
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

// decodeJSON decodes out, what a run printed with -o json, into a T.
func decodeJSON[T any](t testing.TB, out string) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal([]byte(out), &v), out)
	return v
}

// files is the project of the tests.
var files = map[string]string{
	"go.mod":  "module demo\n",
	"main.go": "package main\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get status of a project never indexed says how to index it", func(t *testing.T) {
		assert.Equal(t, "Not indexed -- run '"+cli.Self+" index .' first.\n", run(t, "get", "status"))
		assert.Equal(t, model.Status{}, decodeJSON[model.Status](t, run(t, "get", "status", "-o", "json")))
	})
	t.Run("get status of an indexed project", func(t *testing.T) {
		p.index(t)
		assert.True(t, decodeJSON[model.Status](t, run(t, "get", "status", "-o", "json")).Indexed)
		assert.Contains(t, run(t, "get", "status"), "Indexed")
	})
	t.Run("get status has no keys for -o id", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "status", "-o", "id")
		assert.ErrorIs(t, err, cli.ErrOutput)
	})
}

func TestStatus_String(t *testing.T) {
	t.Run("not indexed says how to index", func(t *testing.T) {
		assert.Equal(t, "Not indexed -- run '"+cli.Self+" index .' first.\n", (&status{}).String())
	})
	t.Run("indexed without a change", func(t *testing.T) {
		assert.Equal(t, "Indexed, no change recorded yet.\n", (&status{Indexed: true}).String())
	})
	t.Run("indexed with the latest change and how to read it", func(t *testing.T) {
		assert.Equal(t, "Indexed, the latest change is 7 ("+cli.Self+" get change 7).\n", (&status{Indexed: true, Head: 7}).String())
	})
}
