package variable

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
	"main.go":    "package main\n\nimport (\n\t\"fmt\"\n\n\t\"demo/lib\"\n)\n\nfunc main() {\n\terr := lib.Helper()\n\tfmt.Println(err)\n}\n",
	"lib/lib.go": "package lib\n\n// Store keeps things.\ntype Store interface {\n\tGet() int\n\tPut(v int)\n}\n\n// Mem is a Store in memory.\ntype Mem struct {\n\tv int\n}\n\n// Get returns the value.\nfunc (m *Mem) Get() int { return m.v }\n\n// Put sets the value.\nfunc (m *Mem) Put(v int) { m.v = v }\n\n// Half has only Get.\ntype Half struct{}\n\n// Get returns zero.\nfunc (h Half) Get() int { return 0 }\n\n// Helper helps.\nfunc Helper() int {\n\tcount := 1\n\tcount++\n\treturn count\n}\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("list variable lists the variables in every output", func(t *testing.T) {
		assert.Equal(t, "NAME   SCOPE   FILE        LINE\ncount  Helper  lib/lib.go  28\n", run(t, "list", "variable", "--name", "count"))
		l := decodeJSON[[]model.Node](t, run(t, "list", "variable", "--name", "err", "--scope", "main", "-o", "json"))
		require.Len(t, l, 1)
		assert.Equal(t, "main.go", l[0].FilePath)
		assert.Equal(t, []string{"Helper"}, idLines(run(t, "list", "variable", "--name", "count", "-o", "id")))
	})
	t.Run("list variable of another scope lists none", func(t *testing.T) {
		assert.Empty(t, run(t, "list", "variable", "--name", "count", "--scope", "main"))
	})
	t.Run("list variable without --name is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "variable")
		assert.ErrorContains(t, err, `"name" not set`)
	})
}

func TestList_Columns(t *testing.T) {
	t.Run("name, scope, file and line", func(t *testing.T) {
		assert.Equal(t, []string{"name", "scope", "file", "line"}, list{}.Columns())
	})
}

func TestList_Rows(t *testing.T) {
	t.Run("a row per variable", func(t *testing.T) {
		assert.Equal(t, [][]string{{"v", "F", "a.go", "3"}}, list{{Name: "v", Scope: "F", FilePath: "a.go", Line: 3}}.Rows())
	})
}

func TestList_Keys(t *testing.T) {
	t.Run("the scopes", func(t *testing.T) {
		assert.Equal(t, []string{"F", "G"}, list{{Scope: "F"}, {Scope: "G"}}.Keys())
	})
}
