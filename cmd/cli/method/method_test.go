package method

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

	t.Run("list method prints the methods in every output", func(t *testing.T) {
		assert.Equal(t, "Found 2 methods for Mem:\n - Get (lib/lib.go:15)\n - Put (lib/lib.go:18)\n", run(t, "list", "method", "--type", "Mem"))
		l := decodeJSON[list](t, run(t, "list", "method", "--type", "Half", "-o", "json"))
		assert.Equal(t, "Half", l.Type)
		require.Len(t, l.Methods, 1)
		assert.Equal(t, "Get", l.Methods[0].Name)
		assert.Equal(t, []string{"lib/lib.go:Get", "lib/lib.go:Put"}, idLines(run(t, "list", "method", "--type", "Mem", "-o", "id")))
	})
	t.Run("list method without --type is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "method")
		assert.ErrorContains(t, err, `"type" not set`)
	})
}

func TestList_String(t *testing.T) {
	t.Run("a line per method", func(t *testing.T) {
		l := &list{Type: "T", Methods: []*model.Node{{Name: "M", FilePath: "a.go", Line: 2}}, Locations: []string{"a.go"}}
		assert.Equal(t, "Found 1 methods for T:\n - M (a.go:2)\n", l.String())
	})
	t.Run("a type of several files says the methods may belong to any", func(t *testing.T) {
		l := &list{Type: "T", Locations: []string{"a.go", "b.go"}}
		assert.Contains(t, l.String(), "Note: T is itself defined in 2 files (a.go, b.go)")
	})
}

func TestList_Keys(t *testing.T) {
	t.Run("the path:Name of the methods", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:M"}, (&list{Methods: []*model.Node{{Name: "M", FilePath: "a.go"}}}).Keys())
	})
}
