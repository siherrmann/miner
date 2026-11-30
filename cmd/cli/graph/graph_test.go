package graph

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	gwmodel "github.com/siherrmann/graphWriter/model"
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

// files is the project of the tests: app calls lib twice.
var files = map[string]string{
	"go.mod":     "module demo\n",
	"app/app.go": "package app\n\nimport \"demo/lib\"\n\nfunc Run() int { return lib.Helper() + lib.Helper() }\n",
	"lib/lib.go": "package lib\n\nfunc Helper() int { return one() }\n\nfunc one() int { return 1 }\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get graph summarizes the folders in every output", func(t *testing.T) {
		out := run(t, "get", "graph")
		assert.Contains(t, out, ". (level=dir): 2 nodes, 1 edges\n")
		assert.Contains(t, out, " - app [dir] (1 symbols)\n")
		assert.Contains(t, out, "   app -> lib (2 calls)\n")

		g := decodeJSON[gwmodel.Graph](t, run(t, "get", "graph", "-o", "json"))
		assert.Len(t, g.Nodes, 2)
		assert.Equal(t, []string{"app", "lib"}, idLines(run(t, "get", "graph", "-o", "id")))
	})
	t.Run("get graph of the symbols of a file sizes them in lines", func(t *testing.T) {
		out := run(t, "get", "graph", "--root", "lib/lib.go", "--level", "symbol")
		assert.Contains(t, out, "(level=symbol)")
		assert.Contains(t, out, "lines)")
	})
	t.Run("get graph --string prints a graphWriter document", func(t *testing.T) {
		out := run(t, "get", "graph", "--string")
		assert.Contains(t, out, "N app ")
		assert.Contains(t, out, "E app lib ")
	})
	t.Run("get graph of an unknown level is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "graph", "--level", "galaxy")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestView_String(t *testing.T) {
	g := gwmodel.Graph{
		Attributes: map[string]string{model.AttrRoot: "core", model.AttrLevel: "dir"},
		Nodes:      []gwmodel.Node{{ID: "core/a", Attributes: map[string]string{model.AttrKind: "dir", model.AttrWeight: "3"}}},
		Edges: []gwmodel.Edge{
			{From: "core/a", To: "core/b", Attributes: map[string]string{model.AttrWeight: "2", model.AttrInterface: "Runner", model.AttrApproximate: "true"}},
			{From: "core/a", To: "core/c", Attributes: map[string]string{model.AttrWeight: "1", model.AttrApproximate: "true"}},
		},
	}
	t.Run("the summary has a line per node and edge", func(t *testing.T) {
		assert.Equal(t, "core (level=dir): 1 nodes, 2 edges\n"+
			" - core/a [dir] (3 symbols)\n"+
			"   core/a -> core/b (2 calls) (via interface Runner)\n"+
			"   core/a -> core/c (1 calls) (approximate)\n", (&view{Graph: g}).String())
	})
	t.Run("symbols are sized in lines", func(t *testing.T) {
		s := gwmodel.Graph{Attributes: map[string]string{model.AttrLevel: model.GraphLevelSymbol}, Nodes: []gwmodel.Node{{ID: "a.go:Run", Attributes: map[string]string{model.AttrKind: "func", model.AttrWeight: "7"}}}}
		assert.Contains(t, (&view{Graph: s}).String(), " - a.go:Run [func] (7 lines)\n")
	})
	t.Run("doc is the graphWriter document", func(t *testing.T) {
		assert.Contains(t, (&view{Graph: g, doc: true}).String(), "E core/a core/b ")
	})
}

func TestView_Keys(t *testing.T) {
	t.Run("the node ids in order", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, (&view{Graph: gwmodel.Graph{Nodes: []gwmodel.Node{{ID: "a"}, {ID: "b"}}}}).Keys())
	})
}
