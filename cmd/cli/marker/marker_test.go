package marker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner"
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
	"go.mod":  "module demo\n",
	"main.go": "package main\n\nfunc main() {}\n",
}

// setup is a resource of one command, update setup, that runs fn on the miner
// of the run: how a test changes the project the way another command would.
func setup(fn func(ctx context.Context, m *miner.Miner) error) func(*cli.CLI) []cli.Command {
	return func(*cli.CLI) []cli.Command {
		return []cli.Command{{Verb: cli.Update, Kind: "setup", Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
			m, err := c.Miner(ctx)
			if err != nil {
				return nil, err
			}
			return nil, fn(ctx, m)
		}}}
	}
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get marker without any history is not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "marker", "before")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("create marker names the head in every output", func(t *testing.T) {
		before := decodeJSON[model.Marker](t, run(t, "create", "marker", "before", "-o", "json"))
		assert.Equal(t, "before", before.Name)

		_, _, err := p.run(t, setup(func(ctx context.Context, m *miner.Miner) error {
			_, err := m.CreateFile(ctx, &model.File{Path: "a.go", Content: "package main\n"})
			return err
		}), "update", "setup")
		require.NoError(t, err)

		out := run(t, "create", "marker", "after")
		after := decodeJSON[model.Marker](t, run(t, "get", "marker", "after", "-o", "json"))
		assert.Greater(t, after.Seq, before.Seq)
		assert.Equal(t, fmt.Sprintf("NAME   SEQ\nafter  %d\n", after.Seq), out)
		assert.Equal(t, []string{"after"}, idLines(run(t, "create", "marker", "after", "-o", "id")))
	})
	t.Run("create marker refuses a name that is a number", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "marker", "42")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("get marker prints the marker in every output", func(t *testing.T) {
		assert.Contains(t, run(t, "get", "marker", "before"), "before")
		assert.Equal(t, []string{"before"}, idLines(run(t, "get", "marker", "before", "-o", "id")))
		_, _, err := p.run(t, Resource, "get", "marker", "nope")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("list marker lists the markers oldest first in every output", func(t *testing.T) {
		assert.Equal(t, []string{"before", "after"}, idLines(run(t, "list", "marker", "-o", "id")))
		listed := decodeJSON[[]model.Marker](t, run(t, "list", "marker", "-o", "json"))
		require.Len(t, listed, 2)
		assert.Equal(t, "before", listed[0].Name)
		assert.Contains(t, run(t, "list", "marker"), "NAME")
	})
	t.Run("revert marker restores the files changed since in every output", func(t *testing.T) {
		got := decodeJSON[map[string]any](t, run(t, "revert", "marker", "before", "-o", "json"))
		assert.Equal(t, map[string]any{"revertedTo": "before", "files": []any{"a.go"}}, got)
		_, err := p.st.Stat(t.Context(), "a.go")
		assert.ErrorIs(t, err, store.ErrNotFound)

		assert.Equal(t, "reverted 1 file(s) to after\n  a.go\n", run(t, "revert", "marker", "after"))
		assert.Equal(t, "package main\n", p.read(t, "a.go"), "the revert itself is reverted")
		assert.Equal(t, []string{"a.go"}, idLines(run(t, "revert", "marker", "before", "-o", "id")))
	})
	t.Run("delete marker forgets it in every output", func(t *testing.T) {
		assert.Equal(t, "deleted marker after\n", run(t, "delete", "marker", "after"))
		assert.Equal(t, cli.Done{Verb: cli.Delete, Kind: "marker", Key: "before"}, decodeJSON[cli.Done](t, run(t, "delete", "marker", "before", "-o", "json")))
		assert.Empty(t, idLines(run(t, "list", "marker", "-o", "id")))
		run(t, "create", "marker", "again")
		assert.Equal(t, []string{"again"}, idLines(run(t, "delete", "marker", "again", "-o", "id")))
	})
}

func TestMarker_Columns(t *testing.T) {
	t.Run("name and seq", func(t *testing.T) {
		assert.Equal(t, []string{"name", "seq"}, (&marker{}).Columns())
	})
}

func TestMarker_Rows(t *testing.T) {
	t.Run("one row", func(t *testing.T) {
		assert.Equal(t, [][]string{{"m", "3"}}, (&marker{Name: "m", Seq: 3}).Rows())
	})
}

func TestMarker_Keys(t *testing.T) {
	t.Run("the name", func(t *testing.T) {
		assert.Equal(t, []string{"m"}, (&marker{Name: "m"}).Keys())
	})
}

func TestMarkerList_Columns(t *testing.T) {
	t.Run("name and seq", func(t *testing.T) {
		assert.Equal(t, []string{"name", "seq"}, markerList{}.Columns())
	})
}

func TestMarkerList_Rows(t *testing.T) {
	t.Run("a row per marker", func(t *testing.T) {
		assert.Equal(t, [][]string{{"a", "1"}, {"b", "2"}}, markerList{{Name: "a", Seq: 1}, {Name: "b", Seq: 2}}.Rows())
	})
}

func TestMarkerList_Keys(t *testing.T) {
	t.Run("the names", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, markerList{{Name: "a"}, {Name: "b"}}.Keys())
	})
}

func TestReverted_String(t *testing.T) {
	t.Run("says how many files went back, and which", func(t *testing.T) {
		assert.Equal(t, "reverted 2 file(s) to m\n  a.go\n  b.go\n", (&reverted{To: "m", Files: []string{"a.go", "b.go"}}).String())
	})
}

func TestReverted_Keys(t *testing.T) {
	t.Run("the files", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&reverted{Files: []string{"a.go"}}).Keys())
	})
}
