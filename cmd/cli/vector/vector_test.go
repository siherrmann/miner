package vector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

// embed is a resource of one command, update setup, that puts the folder
// docs at the level embed and indexes again: its atoms wait for vectors.
func embed(*cli.CLI) []cli.Command {
	return []cli.Command{{Verb: cli.Update, Kind: "setup", Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
		m, err := c.Miner(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := m.UpdateFolder(ctx, &model.Folder{Path: "docs", Level: "embed"}); err != nil {
			return nil, err
		}
		_, err = m.Index(ctx, &model.Index{}, nil)
		return nil, err
	}}}
}

// vectorLines are the lines of create vector for atoms, vectors of d values.
func vectorLines(t *testing.T, atoms []cli.Atom, d int) string {
	t.Helper()
	var b strings.Builder
	for i, a := range atoms {
		v := make([]float32, d)
		v[i%d] = 1
		raw, err := json.Marshal(map[string]any{"hash": a.Hash, "vector": v})
		require.NoError(t, err)
		fmt.Fprintln(&b, string(raw))
	}
	return b.String()
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	_, _, err := p.run(t, embed, "update", "setup")
	require.NoError(t, err)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}
	// hashes are the atoms create vector stores a vector of.
	var hashes []string
	pending := func(t *testing.T, sig string) []cli.Atom {
		t.Helper()
		return decodeJSON[[]cli.Atom](t, run(t, "list", "vector", "--pending", "--sig", sig, "-o", "json"))
	}

	t.Run("without stored vectors or --sig the signature is missing", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "vector")
		assert.ErrorIs(t, err, model.ErrNotFound)
		_, _, err = p.run(t, Resource, "list", "vector", "--pending")
		assert.ErrorIs(t, err, errNoSig)
		_, _, err = p.runStdin(t, Resource, "", "create", "vector", "--stdin")
		assert.ErrorIs(t, err, errNoSig)
	})
	t.Run("list vector without --pending is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "vector", "--sig", "emb")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("get vector counts the waiting atoms before any is stored in every output", func(t *testing.T) {
		assert.Equal(t, "No vectors stored. 2 atoms wait for one ('"+cli.Self+" list vector --pending --sig <signature>').\n", run(t, "get", "vector", "--sig", "emb"))
		assert.Equal(t, state{Pending: 2}, decodeJSON[state](t, run(t, "get", "vector", "--sig", "emb", "-o", "json")))
		assert.Empty(t, idLines(run(t, "get", "vector", "--sig", "emb", "-o", "id")))
	})
	t.Run("list vector lists the waiting atoms in every output", func(t *testing.T) {
		atoms := pending(t, "emb")
		require.Len(t, atoms, 2)
		for _, a := range atoms {
			assert.Equal(t, "docs/guide.md", a.Path)
			assert.NotEmpty(t, a.Read)
		}
		out := run(t, "list", "vector", "--pending", "--sig", "emb")
		assert.True(t, strings.HasPrefix(out, "2 atoms without a vector (signature emb)\n"), out)
		assert.Len(t, idLines(run(t, "list", "vector", "--pending", "--sig", "emb", "--limit", "1", "-o", "id")), 1)
	})
	t.Run("create vector stores the vectors of the waiting atoms and reports the rest in every output", func(t *testing.T) {
		atoms := pending(t, "emb")
		for _, a := range atoms {
			hashes = append(hashes, a.Hash)
		}
		in := vectorLines(t, atoms[:1], 3) + `{"hash": "00ff", "vector": [1, 2, 3]}` + "\n"
		out, _, err := p.runStdin(t, Resource, in, "create", "vector", "--stdin", "--sig", "emb", "-o", "json")
		require.NoError(t, err)
		put := decodeJSON[cli.Put](t, out)
		assert.Equal(t, cli.Put{Signature: "emb", Stored: 1, Skipped: 1, Skips: put.Skips}, put)
		assert.Equal(t, 2, put.Skips[0].Line)

		path := filepath.Join(t.TempDir(), "vectors.jsonl")
		require.NoError(t, os.WriteFile(path, []byte(vectorLines(t, pending(t, "emb"), 3)), 0o600))
		out = run(t, "create", "vector", "--from", path)
		assert.Contains(t, out, "Stored the vectors of 1 atoms under emb.", "the signature defaults to the stored one")
		assert.Empty(t, pending(t, "emb"))
		assert.Equal(t, []string{"emb"}, idLines(run(t, "create", "vector", "--stdin", "-o", "id")))
	})
	t.Run("get vector describes the stored vectors in every output", func(t *testing.T) {
		assert.Equal(t, "Vectors of emb, 3 values each. 0 atoms wait for one.\n", run(t, "get", "vector"))
		st := decodeJSON[state](t, run(t, "get", "vector", "-o", "json"))
		assert.Equal(t, "emb", st.Sig)
		assert.Equal(t, 3, st.Dim)
		assert.True(t, st.Stored)
		assert.NotZero(t, st.Sum)
		assert.Equal(t, []string{"emb"}, idLines(run(t, "get", "vector", "-o", "id")))
	})
	t.Run("another embedder than the stored one is refused", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, vectorLines(t, nil, 3), "create", "vector", "--stdin", "--sig", "other")
		assert.Error(t, err)
		_, _, err = p.run(t, Resource, "list", "vector", "--pending", "--sig", "other")
		assert.Error(t, err)
	})
	t.Run("delete vector drops the stored vectors in every output", func(t *testing.T) {
		require.Len(t, hashes, 2)
		assert.Equal(t, "deleted 1 vectors\n", run(t, "delete", "vector", "--keep", hashes[0]))
		assert.Equal(t, []string{hashes[1]}, idLines(run(t, "list", "vector", "--pending", "-o", "id")))
		assert.Empty(t, idLines(run(t, "delete", "vector", "--keep", hashes[0], "-o", "id")))
		assert.Equal(t, map[string]any{"deleted": 1.0}, decodeJSON[map[string]any](t, run(t, "delete", "vector", "-o", "json")))
		_, _, err := p.run(t, Resource, "get", "vector")
		assert.ErrorIs(t, err, model.ErrNotFound, "the signature went too")
	})
	t.Run("delete vector refuses a --keep that is no hash", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "delete", "vector", "--keep", "../x")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestSigOf(t *testing.T) {
	st, err := local.New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	m, err := miner.Open(t.Context(), miner.Options{Store: st, CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })

	t.Run("a given signature is it", func(t *testing.T) {
		sig, err := sigOf(t.Context(), m, "emb")
		require.NoError(t, err)
		assert.Equal(t, "emb", sig)
	})
	t.Run("none given and none stored is an error", func(t *testing.T) {
		_, err := sigOf(t.Context(), m, "")
		assert.ErrorIs(t, err, errNoSig)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestDecodeVectorLine(t *testing.T) {
	t.Run("a line decodes", func(t *testing.T) {
		v, err := decodeVectorLine([]byte(`{"hash": "ab", "vector": [1, 0.5]}`))
		require.NoError(t, err)
		assert.Equal(t, model.Vector{Hash: "ab", Values: []float32{1, 0.5}}, v)
	})
	for name, line := range map[string]string{
		"an empty vector is refused":  `{"hash": "ab", "vector": []}`,
		"a bad hash is refused":       `{"hash": "AB", "vector": [1]}`,
		"an unknown field is refused": `{"hash": "ab", "vector": [1], "rows": [1]}`,
		"a string vector is refused":  `{"hash": "ab", "vector": "1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeVectorLine([]byte(line))
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
	t.Run("a vector over the bound is refused", func(t *testing.T) {
		raw, err := json.Marshal(map[string]any{"hash": "ab", "vector": make([]float32, maxDim+1)})
		require.NoError(t, err)
		_, err = decodeVectorLine(raw)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func FuzzDecodeVectorLine(f *testing.F) {
	f.Add([]byte(`{"hash": "ab", "vector": [1, 0.5]}`))
	f.Add([]byte(`{"hash": "ab", "vector": null}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		v, err := decodeVectorLine(line)
		if err != nil {
			return
		}
		assert.NoError(t, cli.CheckHash(v.Hash))
		assert.True(t, len(v.Values) >= 1 && len(v.Values) <= maxDim, "the vector is bounded")
	})
}

func TestState_String(t *testing.T) {
	t.Run("nothing stored", func(t *testing.T) {
		assert.Contains(t, (&state{Pending: 2}).String(), "No vectors stored. 2 atoms wait")
	})
	t.Run("what is stored", func(t *testing.T) {
		assert.Equal(t, "Vectors of e, 3 values each. 1 atoms wait for one.", (&state{Sig: "e", Dim: 3, Stored: true, Pending: 1}).String())
	})
}

func TestState_Keys(t *testing.T) {
	t.Run("the signature, none without", func(t *testing.T) {
		assert.Equal(t, []string{"e"}, (&state{Sig: "e"}).Keys())
		assert.Empty(t, (&state{}).Keys())
	})
}

func TestDeleted_String(t *testing.T) {
	t.Run("how many went", func(t *testing.T) {
		assert.Equal(t, "deleted 3 vectors", (&deleted{Count: 3}).String())
	})
}

func TestDeleted_Keys(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		assert.Empty(t, (&deleted{Count: 3}).Keys())
	})
}
