package comment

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
	"go.mod":     "module demo\n",
	"lib/lib.go": "package lib\n\n// Helper helps.\nfunc Helper() int {\n\t// one\n\treturn 1\n}\n\nfunc Other() int { return 2 }\n",
	"lib/b.go":   "package lib\n\n// B is b.\nfunc B() {}\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("update comment writes the doc comment in every output", func(t *testing.T) {
		assert.Equal(t, "Wrote the comment of Other in lib/lib.go\n", run(t, "update", "comment", "lib/lib.go:Other", "--text", `Other returns two.\nAlways.`))
		assert.Contains(t, p.read(t, "lib/lib.go"), "// Other returns two.\n// Always.\nfunc Other()")

		c := decodeJSON[model.Comment](t, run(t, "update", "comment", "Other", "--text", "Other is two.", "-o", "json"))
		require.NotNil(t, c.Node)
		assert.Equal(t, "Other", c.Node.Name)
		assert.Equal(t, []string{"lib/lib.go:Other"}, idLines(run(t, "update", "comment", "Other", "--text", "Other is 2.", "-o", "id")))
	})
	t.Run("update comment reads the text from stdin", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, "Helper helps a lot.\n", "update", "comment", "lib/lib.go:Helper", "--stdin")
		require.NoError(t, err)
		assert.Contains(t, p.read(t, "lib/lib.go"), "// Helper helps a lot.\nfunc Helper()")
	})
	t.Run("update comment without text is refused with the command to give it", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "comment", "Other")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "update comment Other --text")
	})
	t.Run("update comment --batch writes several and reports the missing ones", func(t *testing.T) {
		out := run(t, "update", "comment", "lib/lib.go", "--batch", "--text", "Helper: Helper is one.\nOther: Other is two.\nNope: gone.")
		assert.Equal(t, "Wrote 2 comment(s) in lib/lib.go: Helper, Other\nNot found in that file, so not written: Nope\n", out)

		c := decodeJSON[model.Comment](t, run(t, "update", "comment", "lib/lib.go", "--batch", "--text", "Helper: H.", "-o", "json"))
		assert.Equal(t, []string{"Helper"}, c.Done)
		assert.Equal(t, []string{"lib/lib.go:Other"}, idLines(run(t, "update", "comment", "lib/lib.go", "--batch", "--text", "Other: O.", "-o", "id")))
	})
	t.Run("delete comment --doc-only keeps the comments inside the body", func(t *testing.T) {
		assert.Equal(t, "Deleted 2 comment(s) in 1 file(s) of lib/lib.go\n", run(t, "delete", "comment", "lib/lib.go", "--doc-only"))
		assert.Contains(t, p.read(t, "lib/lib.go"), "// one")
		assert.NotContains(t, p.read(t, "lib/lib.go"), "// H.")
	})
	t.Run("delete comment deletes all comments in every output", func(t *testing.T) {
		d := decodeJSON[map[string]any](t, run(t, "delete", "comment", "lib/lib.go", "-o", "json"))
		assert.Equal(t, map[string]any{"scope": "lib/lib.go", "removed": 1.0, "files": []any{"lib/lib.go"}, "kept": 0.0}, d)
		assert.NotContains(t, p.read(t, "lib/lib.go"), "// one")
		assert.Equal(t, []string{"lib/b.go"}, idLines(run(t, "delete", "comment", "lib/b.go", "-o", "id")))
	})
}

func TestComment_String(t *testing.T) {
	t.Run("one comment names the declaration and its file", func(t *testing.T) {
		c := &comment{Ref: "Run", Node: &model.Node{Name: "Run", FilePath: "a.go"}}
		assert.Equal(t, "Wrote the comment of Run in a.go\n", c.String())
	})
	t.Run("a comment without its node names the ref", func(t *testing.T) {
		assert.Equal(t, "Wrote the comment of Run\n", (&comment{Ref: "Run"}).String())
	})
	t.Run("a batch lists what was written and what was not found", func(t *testing.T) {
		c := &comment{Ref: "a.go", Batch: true, Done: []string{"A", "B"}, NotFound: []string{"C"}}
		assert.Equal(t, "Wrote 2 comment(s) in a.go: A, B\nNot found in that file, so not written: C\n", c.String())
	})
}

func TestComment_Keys(t *testing.T) {
	t.Run("one comment is its path:Name", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:Run"}, (&comment{Ref: "Run", Node: &model.Node{Name: "Run", FilePath: "a.go"}}).Keys())
	})
	t.Run("without its node the ref", func(t *testing.T) {
		assert.Equal(t, []string{"Run"}, (&comment{Ref: "Run"}).Keys())
	})
	t.Run("a batch is a path:Name per written comment", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:A", "a.go:B"}, (&comment{Ref: "a.go", Batch: true, Done: []string{"A", "B"}}).Keys())
	})
}

func TestDeleted_String(t *testing.T) {
	t.Run("the count alone when nothing was left", func(t *testing.T) {
		assert.Equal(t, "Deleted 3 comment(s) in 1 file(s) of a.go\n", (&deleted{Scope: "a.go", Removed: 3, Files: []string{"a.go"}}).String())
	})
	t.Run("what was kept, skipped and left alone", func(t *testing.T) {
		d := &deleted{Scope: "lib", Removed: 1, Files: []string{"lib/a.go"}, Kept: 2, Skipped: []string{"lib/x.go"}, Unreadable: []string{"lib/y.txt"}}
		assert.Equal(t, "Deleted 1 comment(s) in 1 file(s) of lib\n"+
			"Kept 2 comment(s) that are instructions to a tool (build constraints, nolint, ...)\n"+
			"Skipped 1 protected file(s), ask the user to change these directly: lib/x.go\n"+
			"Left alone, their comments cannot be told from the text around them: lib/y.txt\n", d.String())
	})
}

func TestDeleted_Keys(t *testing.T) {
	t.Run("the files", func(t *testing.T) {
		assert.Equal(t, []string{"a.go", "b.go"}, (&deleted{Files: []string{"a.go", "b.go"}}).Keys())
	})
}
