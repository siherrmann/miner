package row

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

// files is a project of one source file and one document of two sections:
// three atoms.
var files = map[string]string{
	"a.go":          "package main\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n",
	"docs/guide.md": "# Guide\n\nThe scheduler runs jobs.\n\n## Memory\n\nThe allocator hands out pages.\n",
}

// withRecall is the row commands and the recall commands, which configure
// the signature.
func withRecall(c *cli.CLI) []cli.Command { return append(Resource(c), recall.Resource(c)...) }

// rowLines are the lines of create row for atoms: two tokens and rows of
// width d each.
func rowLines(t *testing.T, atoms []cli.Atom, d int) string {
	t.Helper()
	var b strings.Builder
	for i, a := range atoms {
		rows := make([]float32, 2*d)
		rows[i%d], rows[d+i%d] = 1, 1
		raw, err := json.Marshal(model.Row{Hash: a.Hash, Tokens: []int32{1, 2}, Rows: rows})
		require.NoError(t, err)
		b.Write(append(raw, '\n'))
	}
	return b.String()
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, withRecall, args...)
		require.NoError(t, err)
		return out
	}
	pending := func(t *testing.T, sig string) []cli.Atom {
		t.Helper()
		return decodeJSON[[]cli.Atom](t, run(t, "list", "row", "--sig", sig, "--pending", "-o", "json"))
	}

	t.Run("list row without a signature is refused", func(t *testing.T) {
		_, _, err := p.run(t, withRecall, "list", "row")
		assert.ErrorIs(t, err, cli.ErrNoSignature)
	})
	t.Run("create row without a signature is refused", func(t *testing.T) {
		_, _, err := p.runStdin(t, withRecall, "", "create", "row", "--stdin")
		assert.ErrorIs(t, err, cli.ErrNoSignature)
	})
	t.Run("create row without an input is refused", func(t *testing.T) {
		_, _, err := p.run(t, withRecall, "create", "row", "--sig", "toy")
		assert.ErrorIs(t, err, cli.ErrNoInput)
	})
	run(t, "update", "recall", "--sig", "toy")

	t.Run("list row lists the atoms of the configured signature in every output", func(t *testing.T) {
		atoms := pending(t, "toy")
		require.Len(t, atoms, 3)
		for _, a := range atoms {
			assert.NotEmpty(t, a.Head)
			assert.True(t, strings.HasPrefix(a.Read, a.Head+"\n"), "the model reads the head, then the atom")
		}
		out := run(t, "list", "row", "--pending")
		assert.True(t, strings.HasPrefix(out, "3 atoms without rows (signature toy)\n"), out)
		assert.True(t, strings.HasPrefix(run(t, "list", "row"), "3 atoms (signature toy)\n"))
		assert.Len(t, idLines(run(t, "list", "row", "-o", "id")), 3)
	})
	t.Run("create row stores the rows of the pending atoms and reports the rest in every output", func(t *testing.T) {
		atoms := pending(t, "toy")
		in := rowLines(t, atoms[:2], 4) + `{"hash": "00ff", "tokens": [1], "rows": [1, 2, 3, 4]}` + "\n"
		out, _, err := p.runStdin(t, withRecall, in, "create", "row", "--stdin", "-o", "json")
		require.NoError(t, err)
		put := decodeJSON[cli.Put](t, out)
		assert.Equal(t, cli.Put{Signature: "toy", Stored: 2, Skipped: 1, Skips: []cli.Skip{{Line: 3, Hash: "00ff", Reason: put.Skips[0].Reason}}}, put)
		assert.Len(t, pending(t, "toy"), 1)

		path := filepath.Join(t.TempDir(), "rows.jsonl")
		require.NoError(t, os.WriteFile(path, []byte(rowLines(t, pending(t, "toy"), 4)), 0o600))
		assert.Equal(t, []string{"toy"}, idLines(run(t, "create", "row", "--from", path, "-o", "id")))
		assert.Empty(t, pending(t, "toy"))
	})
	t.Run("create row skips the lines handed in again", func(t *testing.T) {
		in := rowLines(t, decodeJSON[[]cli.Atom](t, run(t, "list", "row", "-o", "json")), 4)
		out, _, err := p.runStdin(t, withRecall, in, "create", "row", "--stdin")
		require.NoError(t, err)
		assert.Contains(t, out, "Stored the rows of 0 atoms under toy.")
		assert.Contains(t, out, "Skipped 3 lines")
	})
	t.Run("create row refuses a row of another width, the lines before are stored", func(t *testing.T) {
		atoms := pending(t, "other")
		require.Len(t, atoms, 3)
		in := rowLines(t, atoms[:1], 4) + rowLines(t, atoms[1:2], 3)
		_, _, err := p.runStdin(t, withRecall, in, "create", "row", "--stdin", "--sig", "other")
		assert.ErrorContains(t, err, "line 2: invalid input: rows of width 3, the lines before have 4")
		assert.Len(t, pending(t, "other"), 2)
	})
	t.Run("create row refuses a line that does not decode", func(t *testing.T) {
		_, _, err := p.runStdin(t, withRecall, "{\"hash\": \"ab\"}\n", "create", "row", "--stdin")
		assert.ErrorContains(t, err, "line 1")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestDecodeRowLine(t *testing.T) {
	t.Run("a line decodes with its width", func(t *testing.T) {
		r, d, err := decodeRowLine([]byte(`{"hash": "ab12", "head": "// a.go", "tokens": [1, 2], "rows": [1, 2, 3, 4, 5, 6]}`))
		require.NoError(t, err)
		assert.Equal(t, 3, d)
		assert.Equal(t, model.Row{Hash: "ab12", Head: "// a.go", Tokens: []int32{1, 2}, Rows: []float32{1, 2, 3, 4, 5, 6}}, r)
	})
	for name, line := range map[string]string{
		"an unknown field is refused":         `{"hash": "ab", "tokens": [1], "rows": [1], "x": 1}`,
		"a hash that is not hex is refused":   `{"hash": "../x", "tokens": [1], "rows": [1]}`,
		"no tokens are refused":               `{"hash": "ab", "tokens": [], "rows": [1]}`,
		"rows that are not whole are refused": `{"hash": "ab", "tokens": [1, 2], "rows": [1, 2, 3]}`,
		"a negative token is refused":         `{"hash": "ab", "tokens": [-1], "rows": [1]}`,
		"a token beyond int32 is refused":     `{"hash": "ab", "tokens": [4294967296], "rows": [1]}`,
		"a float beyond float32 is refused":   `{"hash": "ab", "tokens": [1], "rows": [1e39]}`,
		"a second value is refused":           `{"hash": "ab", "tokens": [1], "rows": [1]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := decodeRowLine([]byte(line))
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
	t.Run("too many tokens are refused", func(t *testing.T) {
		tokens := make([]int32, cli.MaxTokens+1)
		raw, err := json.Marshal(model.Row{Hash: "ab", Tokens: tokens, Rows: make([]float32, len(tokens))})
		require.NoError(t, err)
		_, _, err = decodeRowLine(raw)
		assert.ErrorContains(t, err, "1501 tokens")
	})
	t.Run("a head over the bound is refused", func(t *testing.T) {
		raw, err := json.Marshal(model.Row{Hash: "ab", Head: strings.Repeat("h", maxHeadLen+1), Tokens: []int32{1}, Rows: []float32{1}})
		require.NoError(t, err)
		_, _, err = decodeRowLine(raw)
		assert.ErrorContains(t, err, "head")
	})
}

func FuzzDecodeRowLine(f *testing.F) {
	f.Add([]byte(`{"hash": "ab12", "tokens": [1, 2], "rows": [1, 2, 3, 4]}`))
	f.Add([]byte(`{"hash": "ab12", "head": "// a.go", "tokens": [1], "rows": [0.5]}`))
	f.Add([]byte(`{"hash": "", "tokens": null, "rows": null}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		r, d, err := decodeRowLine(line)
		if err != nil {
			return
		}
		assert.NoError(t, cli.CheckHash(r.Hash))
		assert.LessOrEqual(t, len(r.Head), maxHeadLen)
		assert.True(t, len(r.Tokens) >= 1 && len(r.Tokens) <= cli.MaxTokens, "tokens are bounded")
		assert.True(t, d >= 1 && d <= cli.MaxWidth, "the width is bounded")
		assert.Equal(t, len(r.Tokens)*d, len(r.Rows))
	})
}

func TestPendingRows_take(t *testing.T) {
	t.Run("a hash of one atom is taken once", func(t *testing.T) {
		p := pendingRows{"ab": {"// a.md"}}
		head, why := p.take("ab", "")
		assert.Empty(t, why)
		assert.Equal(t, "// a.md", head)
		_, why = p.take("ab", "")
		assert.Contains(t, why, "not an atom without rows")
	})
	t.Run("a hash of several atoms needs the head", func(t *testing.T) {
		p := pendingRows{"ab": {"// a.md", "// b.md"}}
		_, why := p.take("ab", "")
		assert.Contains(t, why, "give the head")
		head, why := p.take("ab", "// b.md")
		assert.Empty(t, why)
		assert.Equal(t, "// b.md", head)
		head, why = p.take("ab", "")
		assert.Empty(t, why, "one is left")
		assert.Equal(t, "// a.md", head)
	})
	t.Run("an unknown head is reported", func(t *testing.T) {
		_, why := pendingRows{"ab": {"// a.md"}}.take("ab", "// c.md")
		assert.Contains(t, why, "under this head")
	})
	t.Run("an unknown hash is reported", func(t *testing.T) {
		_, why := pendingRows{}.take("cd", "")
		assert.Contains(t, why, "unknown")
	})
}
