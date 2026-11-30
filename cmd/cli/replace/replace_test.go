package replace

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
	"go.mod": "module demo\n",
	"a.go":   "package main\n\nfunc A() { greet() }\n",
	"b.go":   "package main\n\nfunc B() { greet() }\n",
	"c.go":   "package main\n\nfunc greet() {}\n\nfunc C() { println(\"only here\") }\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("replace rewrites every place and says how many", func(t *testing.T) {
		assert.Equal(t, "Successfully replaced 'greet' with 'hello' across 3 locations\n", run(t, "replace", "greet", "--with", "hello"))
		assert.Equal(t, "package main\n\nfunc A() { hello() }\n", p.read(t, "a.go"))
		assert.Contains(t, p.read(t, "c.go"), "func hello() {}")
	})
	t.Run("replace prints the replace as json and the text as id", func(t *testing.T) {
		r := decodeJSON[model.Replace](t, run(t, "replace", "hello", "--with", "hi", "-o", "json"))
		assert.Equal(t, model.Replace{Search: "hello", With: "hi", Count: 3}, r)
		assert.Equal(t, []string{"hi"}, idLines(run(t, "replace", "hi", "--with", "greet", "-o", "id")))
	})
	t.Run("replace of the one place inside a declaration needs --all", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "replace", "only here", "--with", "just here")
		assert.ErrorContains(t, err, "nothing was changed")
		assert.Contains(t, p.read(t, "c.go"), "only here")
		run(t, "replace", "only here", "--with", "just here", "--all")
		assert.Contains(t, p.read(t, "c.go"), "just here")
	})
	t.Run("replace without --with is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "replace", "greet")
		assert.ErrorContains(t, err, `"with" not set`)
	})
	t.Run("replace with an empty search is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "replace", "", "--with", "x")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestReplaced_String(t *testing.T) {
	t.Run("a replace says the count", func(t *testing.T) {
		assert.Equal(t, "Successfully replaced 'a' with 'b' across 2 locations\n", (&replaced{Search: "a", With: "b", Count: 2}).String())
	})
	t.Run("a replace lists the files it left alone", func(t *testing.T) {
		out := (&replaced{Search: "a", With: "b", Count: 2, Skipped: []string{".env"}}).String()
		assert.Contains(t, out, "Skipped 1 blacklisted file(s), ask the user to change these directly:\n  - .env\n")
	})
}

func TestReplaced_Keys(t *testing.T) {
	t.Run("the key is the text searched for", func(t *testing.T) {
		assert.Equal(t, []string{"a"}, (&replaced{Search: "a", With: "b"}).Keys())
	})
}
