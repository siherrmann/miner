package background

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/index"
	"github.com/siherrmann/miner/cmd/cli/recall"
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

// files is a project of one document.
var files = map[string]string{"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n"}

// withRecall is the background commands and the recall commands, which
// configure the signature.
func withRecall(c *cli.CLI) []cli.Command { return append(Resource(c), recall.Resource(c)...) }

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, withRecall, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("without a signature at all it is refused", func(t *testing.T) {
		_, _, err := p.run(t, withRecall, "get", "background")
		assert.ErrorIs(t, err, cli.ErrNoSignature)
		_, _, err = p.runStdin(t, withRecall, `{"tokens": [7], "rows": [1]}`, "create", "background", "--stdin")
		assert.ErrorIs(t, err, cli.ErrNoSignature)
	})
	run(t, "update", "recall", "--sig", "toy")

	t.Run("get background says the rows are missing in every output", func(t *testing.T) {
		assert.Equal(t, "The background rows of toy are missing: the model reads \"Was steht in diesem Text?\" like a question ('"+cli.Self+" create background' hands them in).\n", run(t, "get", "background"))
		assert.Equal(t, map[string]any{"sig": "toy", "pending": true, "question": "Was steht in diesem Text?"}, decodeJSON[map[string]any](t, run(t, "get", "background", "-o", "json")))
		assert.Equal(t, []string{"toy"}, idLines(run(t, "get", "background", "-o", "id")))
	})
	t.Run("create background stores the rows under the configured signature in every output", func(t *testing.T) {
		out, _, err := p.runStdin(t, withRecall, `{"tokens": [7, 8], "rows": [1, 0, 0, 1]}`, "create", "background", "--stdin", "-o", "json")
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"sig": "toy", "tokens": 2.0, "width": 2.0, "pending": false}, decodeJSON[map[string]any](t, out))
		assert.Equal(t, "The background rows of toy are handed in.\n", run(t, "get", "background"))

		path := filepath.Join(t.TempDir(), "background.json")
		require.NoError(t, os.WriteFile(path, []byte("{\n  \"tokens\": [7],\n  \"rows\": [0.5, 0.5]\n}\n"), 0o600))
		assert.Equal(t, "Stored the background rows (1 tokens of width 2) under other.\n", run(t, "create", "background", "--from", path, "--sig", "other"))
		assert.Equal(t, []string{"other"}, idLines(run(t, "create", "background", "--from", path, "--sig", "other", "-o", "id")))
		assert.Equal(t, []string{"other"}, idLines(run(t, "get", "background", "--sig", "other", "-o", "id")))
	})
	t.Run("create background refuses an input that does not decode and stores nothing", func(t *testing.T) {
		_, _, err := p.runStdin(t, withRecall, `{"tokens": [7]`, "create", "background", "--stdin", "--sig", "third")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.Contains(t, run(t, "get", "background", "--sig", "third"), "missing")
	})
	t.Run("create background without an input is refused", func(t *testing.T) {
		_, _, err := p.run(t, withRecall, "create", "background")
		assert.ErrorIs(t, err, cli.ErrNoInput)
	})
}

func TestDecodeBackground(t *testing.T) {
	t.Run("an object over several lines decodes with its width", func(t *testing.T) {
		b, d, err := decodeBackground([]byte("{\n  \"tokens\": [7],\n  \"rows\": [0.5, 0.5]\n}\n"))
		require.NoError(t, err)
		assert.Equal(t, model.Background{Tokens: []int32{7}, Rows: []float32{0.5, 0.5}}, b)
		assert.Equal(t, 2, d)
	})
	for name, in := range map[string]string{
		"a hash is no field of it":            `{"hash": "ab", "tokens": [7], "rows": [1]}`,
		"rows that are not whole are refused": `{"tokens": [7, 8], "rows": [1]}`,
		"an array is refused":                 `[1, 2]`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := decodeBackground([]byte(in))
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
}

func FuzzDecodeBackground(f *testing.F) {
	f.Add([]byte(`{"tokens": [7], "rows": [0.5, 0.5]}`))
	f.Add([]byte(`{"tokens": [], "rows": []}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		b, d, err := decodeBackground(raw)
		if err != nil {
			return
		}
		assert.True(t, len(b.Tokens) >= 1 && len(b.Tokens) <= cli.MaxTokens, "tokens are bounded")
		assert.True(t, d >= 1 && d <= cli.MaxWidth, "the width is bounded")
		assert.Equal(t, len(b.Tokens)*d, len(b.Rows))
	})
}

func TestBackground_String(t *testing.T) {
	t.Run("what was stored", func(t *testing.T) {
		assert.Equal(t, "Stored the background rows (2 tokens of width 4) under s.", (&background{Sig: "s", Tokens: 2, Width: 4}).String())
	})
	t.Run("the rows are missing", func(t *testing.T) {
		assert.Contains(t, (&background{Sig: "s", Pending: true}).String(), "are missing")
	})
	t.Run("the rows are handed in", func(t *testing.T) {
		assert.Equal(t, "The background rows of s are handed in.", (&background{Sig: "s"}).String())
	})
}

func TestBackground_Keys(t *testing.T) {
	t.Run("the signature", func(t *testing.T) {
		assert.Equal(t, []string{"s"}, (&background{Sig: "s"}).Keys())
	})
}
