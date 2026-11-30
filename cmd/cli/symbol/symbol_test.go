package symbol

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

	t.Run("list symbol lists the declarations in every output", func(t *testing.T) {
		out := run(t, "list", "symbol", "--file", "lib/lib.go")
		assert.Contains(t, out, "TYPE       NAME      LINE  END  DOC\ninterface  Store     4     7    Store keeps things.\n")
		assert.Contains(t, out, "func       Mem.Get   15    15   Get returns the value.\n")
		l := decodeJSON[list](t, run(t, "list", "symbol", "--file", "lib/lib.go", "-o", "json"))
		require.Len(t, l, 7)
		assert.Equal(t, model.Symbol{Type: "func", Name: "Get", Scope: "Mem", Line: 15, EndLine: 15, DocComment: "Get returns the value."}, l[2])
		assert.Equal(t, []string{"Store", "Mem", "Mem.Get", "Mem.Put", "Half", "Half.Get", "Helper"}, idLines(run(t, "list", "symbol", "--file", "lib/lib.go", "-o", "id")))
	})
	t.Run("list symbol of a file without declarations lists none", func(t *testing.T) {
		assert.Empty(t, run(t, "list", "symbol", "--file", "go.mod"))
	})
	t.Run("list symbol without --file is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "symbol")
		assert.ErrorContains(t, err, `"file" not set`)
	})
}

func TestQualified(t *testing.T) {
	t.Run("a method is Scope.Name", func(t *testing.T) {
		assert.Equal(t, "T.M", qualified(model.Symbol{Name: "M", Scope: "T"}))
	})
	t.Run("a top-level name is itself", func(t *testing.T) {
		assert.Equal(t, "F", qualified(model.Symbol{Name: "F"}))
	})
}

func TestList_Columns(t *testing.T) {
	t.Run("type, name, line, end and doc", func(t *testing.T) {
		assert.Equal(t, []string{"type", "name", "line", "end", "doc"}, list{}.Columns())
	})
}

func TestList_Rows(t *testing.T) {
	t.Run("a row per symbol", func(t *testing.T) {
		l := list{{Type: "func", Name: "M", Scope: "T", Line: 2, EndLine: 4, DocComment: "M does."}}
		assert.Equal(t, [][]string{{"func", "T.M", "2", "4", "M does."}}, l.Rows())
	})
}

func TestList_Keys(t *testing.T) {
	t.Run("the qualified names", func(t *testing.T) {
		assert.Equal(t, []string{"T.M", "F"}, list{{Name: "M", Scope: "T"}, {Name: "F"}}.Keys())
	})
}
