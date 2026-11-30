package line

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

func TestResource(t *testing.T) {
	p := newProject(t, map[string]string{"notes.txt": "one\ntwo\nthree\n"}).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("create line inserts after a line in every output", func(t *testing.T) {
		assert.Equal(t, "inserted 1 line after line 1 in notes.txt\n", run(t, "create", "line", "notes.txt", "--after", "1", "--content", "one and a half"))
		assert.Equal(t, "one\none and a half\ntwo\nthree\n", p.read(t, "notes.txt"))
		l := decodeJSON[model.Line](t, run(t, "create", "line", "notes.txt", "--after", "0", "--content", "zero", "-o", "json"))
		assert.Equal(t, model.Line{Path: "notes.txt", Text: "zero"}, l)
		assert.Equal(t, []string{"notes.txt"}, idLines(run(t, "create", "line", "notes.txt", "--after", "5", "--content", "four", "-o", "id")))
		assert.Equal(t, "zero\none\none and a half\ntwo\nthree\nfour\n", p.read(t, "notes.txt"))
	})
	t.Run("create line reads the text from stdin", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, "a\nb", "create", "line", "notes.txt", "--after", "6", "--stdin")
		require.NoError(t, err)
		assert.Equal(t, "zero\none\none and a half\ntwo\nthree\nfour\na\nb\n", p.read(t, "notes.txt"))
	})
	t.Run("create line without text or --after is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "line", "notes.txt", "--after", "1")
		assert.ErrorIs(t, err, model.ErrInvalid)
		_, _, err = p.run(t, Resource, "create", "line", "notes.txt", "--content", "x")
		assert.ErrorContains(t, err, `"after" not set`)
	})
	t.Run("create line past the end is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "line", "notes.txt", "--after", "99", "--content", "x")
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("update line replaces a range in every output", func(t *testing.T) {
		assert.Equal(t, "replaced lines 7-8 of notes.txt\n", run(t, "update", "line", "notes.txt", "--start", "7", "--end", "8", "--content", "ab"))
		l := decodeJSON[model.Line](t, run(t, "update", "line", "notes.txt", "--start", "1", "--end", "1", "--content", "ZERO", "-o", "json"))
		assert.Equal(t, model.Line{Path: "notes.txt", Start: 1, End: 1, Text: "ZERO"}, l)
		_, _, err := p.runStdin(t, Resource, "1.5", "update", "line", "notes.txt", "--start", "3", "--end", "3", "--stdin", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, "ZERO\none\n1.5\ntwo\nthree\nfour\nab\n", p.read(t, "notes.txt"))
	})
	t.Run("update line with an empty content removes the lines", func(t *testing.T) {
		assert.Equal(t, "deleted lines 7-7 of notes.txt\n", run(t, "update", "line", "notes.txt", "--start", "7", "--end", "7", "--content", ""))
		assert.Equal(t, "ZERO\none\n1.5\ntwo\nthree\nfour\n", p.read(t, "notes.txt"))
	})
	t.Run("update line without text or a range is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "line", "notes.txt", "--start", "1", "--end", "1")
		assert.ErrorIs(t, err, model.ErrInvalid)
		_, _, err = p.run(t, Resource, "update", "line", "notes.txt", "--start", "1", "--content", "x")
		assert.ErrorContains(t, err, `"end" not set`)
		_, _, err = p.run(t, Resource, "update", "line", "notes.txt", "--start", "3", "--end", "2", "--content", "x")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("delete line removes a range in every output", func(t *testing.T) {
		assert.Equal(t, "deleted line notes.txt\n", run(t, "delete", "line", "notes.txt", "--start", "1", "--end", "1"))
		assert.Equal(t, cli.Done{Verb: cli.Delete, Kind: "line", Key: "notes.txt"}, decodeJSON[cli.Done](t, run(t, "delete", "line", "notes.txt", "--start", "2", "--end", "2", "-o", "json")))
		assert.Equal(t, []string{"notes.txt"}, idLines(run(t, "delete", "line", "notes.txt", "--start", "2", "--end", "3", "-o", "id")))
		assert.Equal(t, "one\nfour\n", p.read(t, "notes.txt"))
	})
	t.Run("delete line of a bad range is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "delete", "line", "notes.txt", "--start", "0", "--end", "1")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestLine_String(t *testing.T) {
	t.Run("an insert counts its lines", func(t *testing.T) {
		assert.Equal(t, "inserted 2 lines after line 3 in a.go", (&line{Path: "a.go", After: 3, Text: "a\nb\n"}).String())
	})
	t.Run("a replaced range", func(t *testing.T) {
		assert.Equal(t, "replaced lines 2-4 of a.go", (&line{Path: "a.go", Start: 2, End: 4, Text: "x"}).String())
	})
	t.Run("a range replaced with nothing is deleted", func(t *testing.T) {
		assert.Equal(t, "deleted lines 2-4 of a.go", (&line{Path: "a.go", Start: 2, End: 4}).String())
	})
}

func TestLine_Keys(t *testing.T) {
	t.Run("the path of the file", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&line{Path: "a.go"}).Keys())
	})
}

func TestPlural(t *testing.T) {
	t.Run("one has none", func(t *testing.T) {
		assert.Empty(t, plural(1))
	})
	t.Run("other counts have an s", func(t *testing.T) {
		assert.Equal(t, "s", plural(2))
	})
}
