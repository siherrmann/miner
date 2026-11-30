package descriptor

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
	"lib/lib.go": "package lib\n\nfunc Helper() int { return 1 }\n",
	"lib/b.go":   "package lib\n\nfunc B() {}\n",
	"arch.gw":    "T demo\nN core kind=dir\nD core the core.\nN core/run.go kind=file\nD core/run.go runs it.\nN lib\nD lib the library, again.\nN bare\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("create descriptor records a folder in every output", func(t *testing.T) {
		assert.Equal(t, "lib [dir] (ok)\n  The library.\n  Two lines.\n", run(t, "create", "descriptor", "lib", "--text", `The library.\nTwo lines.`))
		d := decodeJSON[model.Descriptor](t, run(t, "create", "descriptor", "lib/b.go", "--text", "B lives here.", "-o", "json"))
		assert.Equal(t, model.Descriptor{Path: "lib/b.go", Kind: "file", Text: "B lives here.", Status: "ok", Source: "store"}, d)
		assert.Equal(t, []string{"plan/x.go"}, idLines(run(t, "create", "descriptor", "plan/x.go", "--kind", "file", "--text", "planned.", "-o", "id")))
		assert.Contains(t, run(t, "get", "descriptor", "plan/x.go"), "(planned)")
	})
	t.Run("create descriptor of a function writes its doc comment", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, "Helper returns one.", "create", "descriptor", "lib/lib.go:Helper", "--stdin")
		require.NoError(t, err)
		assert.Contains(t, p.read(t, "lib/lib.go"), "// Helper returns one.\nfunc Helper()")
	})
	t.Run("create descriptor refuses a path that has one", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "descriptor", "lib", "--text", "again")
		assert.Error(t, err)
	})
	t.Run("create descriptor without a ref or a text is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "descriptor", "--text", "x")
		assert.ErrorIs(t, err, model.ErrInvalid)
		_, _, err = p.run(t, Resource, "create", "descriptor", "lib/lib.go")
		assert.ErrorIs(t, err, model.ErrInvalid)
		_, _, err = p.run(t, Resource, "create", "descriptor", "lib", "--from", "arch.gw")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("create descriptor --from records a document, updating what has one", func(t *testing.T) {
		assert.Equal(t, "Recorded 3 descriptor(s)\nskipped: bare (no description)\n", run(t, "create", "descriptor", "--from", "arch.gw"))
		assert.Contains(t, run(t, "get", "descriptor", "lib"), "the library, again.")
		assert.Contains(t, run(t, "get", "descriptor", "core/run.go"), "core/run.go [file] (planned)")

		out, _, err := p.runStdin(t, Resource, "N core\nD core the core, from stdin.\n", "create", "descriptor", "--from", "-", "-o", "json")
		require.NoError(t, err)
		assert.Equal(t, recorded{Recorded: []string{"core"}, Skipped: []string{}}, decodeJSON[recorded](t, out))
		_, _, err = p.runStdin(t, Resource, "N core\nD core again.\n", "create", "descriptor", "--from", "-", "-o", "id")
		require.NoError(t, err)
	})
	t.Run("create descriptor --from a missing document is not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "descriptor", "--from", "nope.gw")
		assert.Error(t, err)
	})
	t.Run("update descriptor rewords in every output", func(t *testing.T) {
		assert.Equal(t, "lib [dir] (ok)\n  The lib.\n", run(t, "update", "descriptor", "lib", "--text", "The lib."))
		d := decodeJSON[model.Descriptor](t, run(t, "update", "descriptor", "lib", "--text", "The lib!", "-o", "json"))
		assert.Equal(t, "The lib!", d.Text)
		assert.Equal(t, []string{"lib"}, idLines(run(t, "update", "descriptor", "lib", "--text", "The lib.", "-o", "id")))
	})
	t.Run("update descriptor --confirm keeps a stale descriptor", func(t *testing.T) {
		require.NoError(t, p.st.Write(t.Context(), "lib/b.go", []byte("package lib\n\nfunc B() { _ = 1 }\n")))
		assert.Contains(t, run(t, "get", "descriptor", "lib/b.go"), "(stale)")
		assert.Equal(t, []string{"lib/b.go"}, idLines(run(t, "list", "descriptor", "--stale", "-o", "id")))
		assert.Contains(t, run(t, "update", "descriptor", "lib/b.go", "--confirm"), "lib/b.go [file] (ok)")
		_, _, err := p.run(t, Resource, "update", "descriptor", "lib/b.go", "--confirm", "--text", "x")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("get descriptor shows it in every output", func(t *testing.T) {
		assert.Equal(t, "lib/b.go [file] (ok)\n  B lives here.\n", run(t, "get", "descriptor", "lib/b.go"))
		assert.Equal(t, "lib/b.go", decodeJSON[model.Descriptor](t, run(t, "get", "descriptor", "lib/b.go", "-o", "json")).Path)
		assert.Equal(t, []string{"lib/b.go"}, idLines(run(t, "get", "descriptor", "lib/b.go", "-o", "id")))
	})
	t.Run("get descriptor of a path nothing knows is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "descriptor", "nowhere/x.go")
		assert.Error(t, err)
	})
	t.Run("list descriptor filters in every output", func(t *testing.T) {
		out := run(t, "list", "descriptor", "--folder", "lib", "--kind", "file")
		assert.True(t, strings.HasPrefix(out, "STATUS"), out)
		assert.Contains(t, out, "lib/b.go")
		assert.NotContains(t, out, "lib/lib.go:Helper")
		listed := decodeJSON[[]model.Descriptor](t, run(t, "list", "descriptor", "--status", "planned", "-o", "json"))
		var paths []string
		for _, d := range listed {
			paths = append(paths, d.Path)
		}
		assert.Contains(t, paths, "plan/x.go")
		assert.NotContains(t, paths, "lib")
		assert.Contains(t, idLines(run(t, "list", "descriptor", "-o", "id")), "lib")
	})
	t.Run("delete descriptor forgets it in every output", func(t *testing.T) {
		assert.Equal(t, "deleted 1 descriptor(s) of plan/x.go\n", run(t, "delete", "descriptor", "plan/x.go"))
		assert.Equal(t, deleted{Ref: "core", Count: 2}, decodeJSON[deleted](t, run(t, "delete", "descriptor", "core", "-o", "json")))
		assert.Equal(t, []string{"lib"}, idLines(run(t, "delete", "descriptor", "lib", "-o", "id")))
		_, _, err := p.run(t, Resource, "delete", "descriptor", "lib")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestTextOf(t *testing.T) {
	t.Run("a backslash-n in --text is a line break", func(t *testing.T) {
		got, err := textOf(cli.New(strings.NewReader(""), nil, nil), "a", `one\ntwo`, false)
		require.NoError(t, err)
		assert.Equal(t, "one\ntwo", got)
	})
	t.Run("stdin is taken as it is", func(t *testing.T) {
		got, err := textOf(cli.New(strings.NewReader(`one\ntwo`), nil, nil), "a", "", true)
		require.NoError(t, err)
		assert.Equal(t, `one\ntwo`, got)
	})
	t.Run("an empty text is refused", func(t *testing.T) {
		_, err := textOf(cli.New(strings.NewReader(" \n"), nil, nil), "a", "", true)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestCreateFrom(t *testing.T) {
	p := newProject(t, files).index(t)
	t.Run("a document that parses only in part is recorded as far as it parses", func(t *testing.T) {
		out, _, err := p.runStdin(t, Resource, "N lib\nD lib the lib.\nE broken\n", "create", "descriptor", "--from", "-", "-o", "json")
		require.NoError(t, err)
		r := decodeJSON[recorded](t, out)
		assert.Equal(t, []string{"lib"}, r.Recorded)
		assert.NotEmpty(t, r.ParseErrors)
	})
	t.Run("a node that is refused is skipped with why", func(t *testing.T) {
		out, _, err := p.runStdin(t, Resource, "N x kind=nope\nD x what.\n", "create", "descriptor", "--from", "-", "-o", "json")
		require.NoError(t, err)
		r := decodeJSON[recorded](t, out)
		assert.Empty(t, r.Recorded)
		require.Len(t, r.Skipped, 1)
		assert.True(t, strings.HasPrefix(r.Skipped[0], "x ("), r.Skipped[0])
	})
}

func TestDocument(t *testing.T) {
	p := newProject(t, files).index(t)
	t.Run("a path is read from the project and - from stdin", func(t *testing.T) {
		out, _, err := p.runStdin(t, Resource, "N core\nD core from stdin.\n", "create", "descriptor", "--from", "-", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, []string{"core"}, idLines(out))
		out, _, err = p.run(t, Resource, "create", "descriptor", "--from", "arch.gw", "-o", "id")
		require.NoError(t, err)
		assert.Contains(t, idLines(out), "core/run.go")
	})
	t.Run("a missing document is an error", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "create", "descriptor", "--from", "nope.gw")
		assert.ErrorContains(t, err, "read the document")
	})
}

func TestDescriptor_String(t *testing.T) {
	t.Run("the head and the text indented", func(t *testing.T) {
		d := &descriptor{Path: "a", Kind: "dir", Status: "ok", Text: "one\n\ntwo"}
		assert.Equal(t, "a [dir] (ok)\n  one\n\n  two\n", d.String())
	})
	t.Run("without text the head alone", func(t *testing.T) {
		assert.Equal(t, "a.go [file] (missing)\n", (&descriptor{Path: "a.go", Kind: "file", Status: "missing"}).String())
	})
}

func TestDescriptor_Keys(t *testing.T) {
	t.Run("the path", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&descriptor{Path: "a.go"}).Keys())
	})
}

func TestDescriptorList_Columns(t *testing.T) {
	t.Run("status, kind and path", func(t *testing.T) {
		assert.Equal(t, []string{"status", "kind", "path"}, descriptorList{}.Columns())
	})
}

func TestDescriptorList_Rows(t *testing.T) {
	t.Run("a row per descriptor", func(t *testing.T) {
		l := descriptorList{{Path: "a", Kind: "dir", Status: "ok"}, {Path: "a/b.go", Kind: "file", Status: "stale"}}
		assert.Equal(t, [][]string{{"ok", "dir", "a"}, {"stale", "file", "a/b.go"}}, l.Rows())
	})
	t.Run("no descriptors no rows", func(t *testing.T) {
		assert.Empty(t, descriptorList{}.Rows())
	})
}

func TestDescriptorList_Keys(t *testing.T) {
	t.Run("the paths in order", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, descriptorList{{Path: "a"}, {Path: "b"}}.Keys())
	})
}

func TestRecorded_String(t *testing.T) {
	t.Run("the count, the skipped nodes and the parse problems", func(t *testing.T) {
		r := &recorded{Recorded: []string{"a", "b"}, Skipped: []string{"c (no description)"}, ParseErrors: "line 3: bad"}
		assert.Equal(t, "Recorded 2 descriptor(s)\nskipped: c (no description)\nparse problems: line 3: bad\n", r.String())
	})
	t.Run("nothing recorded", func(t *testing.T) {
		assert.Equal(t, "Recorded 0 descriptor(s)\n", (&recorded{}).String())
	})
}

func TestRecorded_Keys(t *testing.T) {
	t.Run("the recorded paths", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, (&recorded{Recorded: []string{"a", "b"}}).Keys())
	})
}

func TestDeleted_String(t *testing.T) {
	t.Run("how many of which ref", func(t *testing.T) {
		assert.Equal(t, "deleted 2 descriptor(s) of core\n", (&deleted{Ref: "core", Count: 2}).String())
	})
}

func TestDeleted_Keys(t *testing.T) {
	t.Run("the ref", func(t *testing.T) {
		assert.Equal(t, []string{"core"}, (&deleted{Ref: "core"}).Keys())
	})
}
