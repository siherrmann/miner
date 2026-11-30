package tree

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// files is the project of the tests.
var files = map[string]string{
	"go.mod":        "module demo\n",
	"a.go":          "package main\n\nfunc Alpha() {}\n",
	"sub/b.go":      "package sub\n\nfunc B() {}\n",
	"sub/deep/c.go": "package deep\n\nfunc C() {}\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get tree prints the outline in every output", func(t *testing.T) {
		out := run(t, "get", "tree")
		assert.Contains(t, out, "a.go (missing descriptor)\n")
		assert.Contains(t, out, "sub/")
		assert.Contains(t, out, "c.go")

		g := decodeJSON[gwmodel.Graph](t, run(t, "get", "tree", "-o", "json"))
		assert.NotEmpty(t, g.Nodes)
		assert.Contains(t, idLines(run(t, "get", "tree", "-o", "id")), "sub/deep/c.go")
	})
	t.Run("get tree --symbols lists the declarations", func(t *testing.T) {
		assert.Contains(t, run(t, "get", "tree", "--symbols"), "Alpha")
	})
	t.Run("get tree --depth 0 leaves the nested folders out", func(t *testing.T) {
		out := run(t, "get", "tree", "--depth", "0")
		assert.Contains(t, out, "a.go")
		assert.NotContains(t, out, "deep")
	})
	t.Run("get tree --root starts below the project root", func(t *testing.T) {
		out := run(t, "get", "tree", "--root", "sub")
		assert.Contains(t, out, "b.go")
		assert.NotContains(t, out, "a.go")
	})
	t.Run("get tree --string prints a graphWriter document", func(t *testing.T) {
		assert.Contains(t, run(t, "get", "tree", "--string"), "N a.go ")
	})
	t.Run("get tree --budget narrows the depth until it fits", func(t *testing.T) {
		full := run(t, "get", "tree", "--depth", "2")
		shallow := run(t, "get", "tree", "--depth", "0")
		require.Greater(t, len(full), len(shallow))
		out := run(t, "get", "tree", "--depth", "2", "--budget", fmt.Sprint(len(shallow)))
		assert.Equal(t, shallow, out)
	})
	t.Run("get tree --budget cuts what still does not fit", func(t *testing.T) {
		out := run(t, "get", "tree", "--depth", "0", "--budget", "10")
		assert.True(t, strings.HasSuffix(out, "...\n"), out)
	})
	t.Run("get tree --budget leaves the json whole", func(t *testing.T) {
		g := decodeJSON[gwmodel.Graph](t, run(t, "get", "tree", "--budget", "1", "-o", "json"))
		assert.NotEmpty(t, g.Nodes)
	})
}

func TestDepths(t *testing.T) {
	tests := []struct {
		name  string
		start int
		want  []int
	}{
		{"zero is tried once", 0, []int{0}},
		{"unlimited is tried once", -1, []int{-1}},
		{"one narrows to zero", 1, []int{1, 0}},
		{"three counts down", 3, []int{3, 2, 1, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, depths(tt.start))
		})
	}
}

func TestCut(t *testing.T) {
	tests := []struct {
		name string
		s    string
		n    int
		want string
	}{
		{"fits unchanged", "a\nb", 10, "a\nb"},
		{"exact length unchanged", "ab\ncd", 5, "ab\ncd"},
		{"cut at the last line boundary", "aaa\nbbb\nccc", 9, "aaa\nbbb\n..."},
		{"no line break cuts mid-line", "abcdefgh", 4, "abcd\n..."},
		{"a line break at the start is no boundary", "\nabcdef", 3, "\nab\n..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, cut(tt.s, tt.n))
		})
	}
}

func TestOutline(t *testing.T) {
	node := func(id, name, kind, status, desc string) gwmodel.Node {
		return gwmodel.Node{ID: id, Description: desc, Attributes: map[string]string{model.AttrName: name, model.AttrKind: kind, model.AttrStatus: status}}
	}
	t.Run("indents by depth, marks folders and descriptors", func(t *testing.T) {
		g := gwmodel.Graph{Nodes: []gwmodel.Node{
			node("pkg", "pkg", model.KindDir, model.StatusOK, "the package\nsecond line"),
			node("pkg/f.go", "f.go", "file", model.StatusOK, ""),
		}}
		assert.Equal(t, "pkg/\n  : the package\n  : second line\n  f.go\n", outline(g))
	})
	t.Run("status labels", func(t *testing.T) {
		g := gwmodel.Graph{Nodes: []gwmodel.Node{
			node("a", "a", "file", model.StatusMissing, ""),
			node("a/b", "b", "file", "stale", ""),
		}}
		out := outline(g)
		assert.Contains(t, out, "a (missing descriptor)\n")
		assert.Contains(t, out, "b (stale)\n")
	})
	t.Run("an empty tree is no text", func(t *testing.T) {
		assert.Empty(t, outline(gwmodel.Graph{}))
	})
	t.Run("the project root is not indented, what is in it is", func(t *testing.T) {
		g := gwmodel.Graph{
			Attributes: map[string]string{model.AttrRoot: "."},
			Nodes:      []gwmodel.Node{node(".", ".", model.KindDir, model.StatusOK, ""), node("a.go", "a.go", "file", model.StatusOK, "")},
		}
		assert.Equal(t, ".\n  a.go\n", outline(g))
	})
}

func TestView_String(t *testing.T) {
	g := gwmodel.Graph{Nodes: []gwmodel.Node{{ID: "a.go", Attributes: map[string]string{model.AttrName: "a.go"}}}}
	t.Run("the outline", func(t *testing.T) {
		assert.Equal(t, "a.go\n", (&view{Graph: g, outline: "a.go\n"}).String())
	})
	t.Run("doc is the graphWriter document", func(t *testing.T) {
		assert.Contains(t, (&view{Graph: g, doc: true}).String(), "N a.go ")
	})
}

func TestView_Keys(t *testing.T) {
	t.Run("the entry ids in order", func(t *testing.T) {
		assert.Equal(t, []string{"a", "a/b.go"}, (&view{Graph: gwmodel.Graph{Nodes: []gwmodel.Node{{ID: "a"}, {ID: "a/b.go"}}}}).Keys())
	})
}
