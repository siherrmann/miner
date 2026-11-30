package recall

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

// files is a project of one source file and one document of two sections.
var files = map[string]string{
	"a.go":          "package main\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n",
	"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n\n## Memory\n\nThe allocator hands out pages.\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get recall before anything is configured is not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "recall")
		assert.ErrorIs(t, err, model.ErrNotFound)
		assert.ErrorContains(t, err, "update recall --sig")
	})
	t.Run("update recall without --sig is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "recall")
		assert.ErrorContains(t, err, `"sig" not set`)
	})
	t.Run("update recall configures the selection in every output", func(t *testing.T) {
		out := run(t, "update", "recall", "--sig", "toy")
		assert.Contains(t, out, "signature: toy\nscope: every atom of the project\n")
		assert.Contains(t, out, "list row --pending")
		assert.Contains(t, out, "background: missing")

		r := decodeJSON[model.Recall](t, run(t, "update", "recall", "--sig", "toy", "--prefix", "docs", "--no-tests", "--skip-ext", ".css,.svg", "--dir", ".", "-o", "json"))
		assert.Equal(t, "toy", r.Sig)
		assert.Equal(t, model.RowFilter{Prefix: "docs", NoTests: true, SkipExt: []string{".css", ".svg"}}, r.Scope)
		assert.Positive(t, r.Atoms)
		assert.Equal(t, r.Atoms, r.MissingRows)
		assert.Equal(t, []string{"other"}, idLines(run(t, "update", "recall", "--sig", "other", "-o", "id")))
	})
	t.Run("get recall reports the configuration in every output", func(t *testing.T) {
		assert.Contains(t, run(t, "get", "recall"), "signature: other\n")
		assert.Equal(t, "other", decodeJSON[model.Recall](t, run(t, "get", "recall", "-o", "json")).Sig)
		assert.Equal(t, []string{"other"}, idLines(run(t, "get", "recall", "-o", "id")))
	})
}

func TestRecall_String(t *testing.T) {
	for name, tt := range map[string]struct {
		r    recall
		want string
	}{
		"rows missing": {
			r:    recall{Sig: "s", Atoms: 3, MissingRows: 2, MissingBackground: true},
			want: "atoms: 3, 1 with rows, 2 without",
		},
		"the background missing": {r: recall{Sig: "s", Atoms: 3, MissingBackground: true}, want: "background: missing"},
		"a current cloud":        {r: recall{Sig: "s", Atoms: 3, Built: true, Current: true}, want: "cloud: current"},
		"no atoms":               {r: recall{Sig: "s"}, want: "cloud: the scope holds no atoms"},
		"an old cloud":           {r: recall{Sig: "s", Atoms: 3, Built: true}, want: "cloud: built from older rows"},
		"no cloud yet":           {r: recall{Sig: "s", Atoms: 3}, want: "cloud: not built yet"},
	} {
		t.Run(name, func(t *testing.T) {
			out := tt.r.String()
			assert.True(t, strings.HasPrefix(out, "signature: s\nscope: every atom of the project\n"), out)
			assert.Contains(t, out, tt.want)
		})
	}
}

func TestRecall_Keys(t *testing.T) {
	t.Run("the signature", func(t *testing.T) {
		assert.Equal(t, []string{"s"}, (&recall{Sig: "s"}).Keys())
	})
}

func TestScopeText(t *testing.T) {
	t.Run("the whole project", func(t *testing.T) {
		assert.Equal(t, "every atom of the project", scopeText(model.RowFilter{}))
	})
	t.Run("every part in words", func(t *testing.T) {
		s := model.RowFilter{Dir: "src", Prefix: "docs", NoTests: true, SkipExt: []string{".css"}, SkipPrefix: []string{"vendor", "gen"}}
		assert.Equal(t, "indexed folder src; under docs; no tests; without .css; not under vendor, gen", scopeText(s))
	})
}
