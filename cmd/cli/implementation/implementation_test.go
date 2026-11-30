package implementation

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

	t.Run("get implementation says whether a type fulfills in every output", func(t *testing.T) {
		assert.Equal(t, "Mem fulfills Store (Get, Put)\n", run(t, "get", "implementation", "Store", "--type", "Mem"))
		assert.Equal(t, "Half does NOT fulfill Store -- missing: Put\n", run(t, "get", "implementation", "Store", "--type", "Half"))
		ch := decodeJSON[check](t, run(t, "get", "implementation", "Store", "--type", "Half", "-o", "json"))
		assert.Equal(t, check{Implementation: &model.Implementation{Interface: "Store", Type: "Half", Methods: []string{"Get", "Put"}, Missing: []string{"Put"}, Locations: []string{"lib/lib.go"}}}, ch)
		assert.Equal(t, []string{"Mem"}, idLines(run(t, "get", "implementation", "Store", "--type", "Mem", "-o", "id")))
	})
	t.Run("get implementation of no interface is an error", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "implementation", "Mem", "--type", "Half")
		assert.ErrorContains(t, err, "Mem is not a known interface")
	})
	t.Run("get implementation without --type is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "implementation", "Store")
		assert.ErrorContains(t, err, `"type" not set`)
	})
	t.Run("list implementation lists the types in every output", func(t *testing.T) {
		assert.Equal(t, "1 type(s) fulfill Store (Get, Put):\n - Mem\n", run(t, "list", "implementation", "--interface", "Store"))
		l := decodeJSON[list](t, run(t, "list", "implementation", "--interface", "Store", "-o", "json"))
		assert.Equal(t, []string{"Mem"}, l.Types)
		assert.Equal(t, []string{"Mem"}, idLines(run(t, "list", "implementation", "--interface", "Store", "-o", "id")))
	})
	t.Run("list implementation without --interface is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "implementation")
		assert.ErrorContains(t, err, `"interface" not set`)
	})
}

func TestLocationNote(t *testing.T) {
	t.Run("one file no note", func(t *testing.T) {
		assert.Empty(t, locationNote("I", []string{"a.go"}))
	})
	t.Run("several files are named", func(t *testing.T) {
		assert.Equal(t, "Note: I is itself defined in 2 files (a.go, b.go) -- checked against whichever of them matched first\n", locationNote("I", []string{"a.go", "b.go"}))
	})
}

func TestCheck_String(t *testing.T) {
	t.Run("a type that fulfills", func(t *testing.T) {
		assert.Equal(t, "T fulfills I (A, B)\n", (&check{Implementation: &model.Implementation{Interface: "I", Type: "T", Methods: []string{"A", "B"}}, Fulfills: true}).String())
	})
	t.Run("a type that misses methods, of an interface of several files", func(t *testing.T) {
		got := (&check{Implementation: &model.Implementation{Interface: "I", Type: "T", Missing: []string{"B"}, Locations: []string{"a.go", "b.go"}}}).String()
		assert.Equal(t, "T does NOT fulfill I -- missing: B\n"+locationNote("I", []string{"a.go", "b.go"}), got)
	})
}

func TestCheck_Keys(t *testing.T) {
	t.Run("the type when it fulfills", func(t *testing.T) {
		assert.Equal(t, []string{"T"}, (&check{Implementation: &model.Implementation{Type: "T"}, Fulfills: true}).Keys())
	})
	t.Run("none when it does not", func(t *testing.T) {
		assert.Empty(t, (&check{Implementation: &model.Implementation{Type: "T"}}).Keys())
	})
}

func TestList_String(t *testing.T) {
	t.Run("a line per type", func(t *testing.T) {
		assert.Equal(t, "2 type(s) fulfill I (A):\n - T\n - U\n", (&list{Interface: "I", Methods: []string{"A"}, Types: []string{"T", "U"}}).String())
	})
}

func TestList_Keys(t *testing.T) {
	t.Run("the types", func(t *testing.T) {
		assert.Equal(t, []string{"T", "U"}, (&list{Types: []string{"T", "U"}}).Keys())
	})
}
