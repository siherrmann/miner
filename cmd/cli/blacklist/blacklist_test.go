package blacklist

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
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

// files is the project of the tests, with a blacklist file of its own.
var files = map[string]string{
	"go.mod":           "module demo\n",
	"main.go":          "package main\n",
	".miner/blacklist": "# the secrets\n^secret/\n\\.sh$\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("list blacklist lists the patterns in every output", func(t *testing.T) {
		want := []string{"^secret/", `\.sh$`, `(^|/)\.miner(/|$)`}
		assert.Equal(t, strings.Join(want, "\n")+"\n(from .miner/blacklist, one pattern per line)\n", run(t, "list", "blacklist"), "the data folder is always protected")
		assert.Equal(t, model.BlacklistPatterns{Patterns: want, File: ".miner/blacklist", Seeded: true}, decodeJSON[model.BlacklistPatterns](t, run(t, "list", "blacklist", "-o", "json")))
		assert.Equal(t, want, idLines(run(t, "list", "blacklist", "-o", "id")))
	})
	t.Run("get blacklist says whether a path is blacklisted in every output", func(t *testing.T) {
		assert.Equal(t, "secret/key.go is blacklisted (matches \"^secret/\"): no command may change it\n", run(t, "get", "blacklist", "secret/key.go"))
		assert.Equal(t, entry{Path: "main.go"}, decodeJSON[entry](t, run(t, "get", "blacklist", "main.go", "-o", "json")))
		assert.Equal(t, []string{"run.sh"}, idLines(run(t, "get", "blacklist", "run.sh", "-o", "id")))
	})
}

func TestEntry_String(t *testing.T) {
	t.Run("a blacklisted path", func(t *testing.T) {
		assert.Equal(t, "a.sh is blacklisted (matches \"\\\\.sh$\"): no command may change it\n", (&entry{Path: "a.sh", Blacklisted: true, Reason: `\.sh$`}).String())
	})
	t.Run("a path that is not", func(t *testing.T) {
		assert.Equal(t, "a.go is not blacklisted\n", (&entry{Path: "a.go"}).String())
	})
}

func TestEntry_Keys(t *testing.T) {
	t.Run("the path", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&entry{Path: "a.go"}).Keys())
	})
}

func TestPatternList_String(t *testing.T) {
	t.Run("the patterns, then the file they are read from", func(t *testing.T) {
		assert.Equal(t, "a\nb\n(from .miner/blacklist, one pattern per line)\n", (&patternList{Patterns: []string{"a", "b"}, File: ".miner/blacklist", Seeded: true}).String())
	})
	t.Run("without the file the defaults", func(t *testing.T) {
		assert.Contains(t, (&patternList{File: ".miner/blacklist"}).String(), "the built-in defaults: .miner/blacklist does not exist yet")
	})
}

func TestPatternList_Keys(t *testing.T) {
	t.Run("the patterns in order", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, (&patternList{Patterns: []string{"a", "b"}}).Keys())
	})
}
