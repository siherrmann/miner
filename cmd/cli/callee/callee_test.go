package callee

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/index"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	t.Run("list callee prints the callees in every output", func(t *testing.T) {
		assert.Equal(t, "NAME     QUALIFIER  FILE  LINE\nPrintln  fmt              \nHelper   lib              \n", run(t, "list", "callee", "--of", "main"))
		assert.Equal(t, list{{Name: "Println", Qualifier: "fmt"}, {Name: "Helper", Qualifier: "lib"}}, decodeJSON[list](t, run(t, "list", "callee", "--of", "main", "-o", "json")))
		assert.Equal(t, []string{"Println", "Helper"}, idLines(run(t, "list", "callee", "--of", "main.go:main", "-o", "id")))
	})
	t.Run("list callee of a path:Name that names nothing is an error", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "callee", "--of", "main.go:Nope")
		assert.Error(t, err)
	})
	t.Run("list callee without --of is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "callee")
		assert.ErrorContains(t, err, `"of" not set`)
	})
}

func TestList_Columns(t *testing.T) {
	t.Run("name, qualifier, file and line", func(t *testing.T) {
		assert.Equal(t, []string{"name", "qualifier", "file", "line"}, list{}.Columns())
	})
}

func TestList_Rows(t *testing.T) {
	t.Run("a callee outside the project has no line", func(t *testing.T) {
		l := list{{Name: "F", FilePath: "a.go", Line: 2}, {Name: "Println", Qualifier: "fmt"}}
		assert.Equal(t, [][]string{{"F", "", "a.go", "2"}, {"Println", "fmt", "", ""}}, l.Rows())
	})
}

func TestList_Keys(t *testing.T) {
	t.Run("the names", func(t *testing.T) {
		assert.Equal(t, []string{"F", "G"}, list{{Name: "F"}, {Name: "G"}}.Keys())
	})
}
