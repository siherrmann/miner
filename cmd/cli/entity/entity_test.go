package entity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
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
	"docs/guide.md": "# Guide\n\nAda Lovelace runs the scheduler.\n\n## Memory\n\nThe allocator hands out pages.\n",
}

// ents is a resource of one command, update setup, that puts the folder docs
// at the level ents and indexes again: its atoms wait for the entities of the
// extractor in use.
func ents(*cli.CLI) []cli.Command {
	return []cli.Command{{Verb: cli.Update, Kind: "setup", Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
		m, err := c.Miner(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := m.UpdateFolder(ctx, &model.Folder{Path: "docs", Level: "ents"}); err != nil {
			return nil, err
		}
		_, err = m.Index(ctx, &model.Index{}, nil)
		return nil, err
	}}}
}

// entityLines are the lines of create entity for atoms: one entity over the
// first byte of each.
func entityLines(t *testing.T, atoms []cli.Atom) string {
	t.Helper()
	var b strings.Builder
	for _, a := range atoms {
		raw, err := json.Marshal(model.Entity{Hash: a.Hash, Spans: []model.Span{{Start: 0, End: 1, Label: "thing", Score: 0.5}}})
		require.NoError(t, err)
		fmt.Fprintln(&b, string(raw))
	}
	return b.String()
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}
	pending := func(t *testing.T) []cli.Atom {
		t.Helper()
		return decodeJSON[[]cli.Atom](t, run(t, "list", "entity", "--sig", "ext", "--pending", "-o", "json"))
	}

	t.Run("get entity without an extractor in use says the grammars", func(t *testing.T) {
		assert.Equal(t, "The graph build uses the entities of the grammars alone.\n", run(t, "get", "entity"))
		assert.Empty(t, idLines(run(t, "get", "entity", "-o", "id")))
	})
	t.Run("list entity without --sig and no extractor in use is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "entity", "--pending")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "give --sig")
	})
	t.Run("update entity chooses the extractor in every output", func(t *testing.T) {
		assert.Contains(t, run(t, "update", "entity", "--sig", "ext"), "The graph build uses the entities of ext")
		assert.Equal(t, map[string]any{"sig": "ext"}, decodeJSON[map[string]any](t, run(t, "update", "entity", "--sig", "ext", "-o", "json")))
		assert.Equal(t, []string{"ext"}, idLines(run(t, "update", "entity", "--sig", "ext", "-o", "id")))
	})
	t.Run("update entity without --sig is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "entity")
		assert.ErrorContains(t, err, `"sig" not set`)
	})
	_, _, err := p.run(t, ents, "update", "setup")
	require.NoError(t, err)

	t.Run("list entity lists the atoms that wait in every output", func(t *testing.T) {
		atoms := pending(t)
		require.Len(t, atoms, 2)
		for _, a := range atoms {
			assert.Equal(t, "docs/guide.md", a.Path)
		}
		out := run(t, "list", "entity", "--sig", "ext", "--pending")
		assert.True(t, strings.HasPrefix(out, "2 atoms without entities (signature ext)\n"), out)
		assert.Len(t, idLines(run(t, "list", "entity", "--sig", "ext", "--pending", "--limit", "1", "-o", "id")), 1)
		assert.Equal(t, out, run(t, "list", "entity", "--pending"), "the extractor in use is the default")
	})
	t.Run("get entity names the extractor in use in every output", func(t *testing.T) {
		assert.Equal(t, "The graph build uses the entities of ext.\n", run(t, "get", "entity"))
		assert.Equal(t, map[string]any{"sig": "ext"}, decodeJSON[map[string]any](t, run(t, "get", "entity", "-o", "json")))
		assert.Equal(t, []string{"ext"}, idLines(run(t, "get", "entity", "-o", "id")))
	})
	t.Run("list entity refuses another extractor than the one in use and no --pending", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "entity", "--sig", "other", "--pending")
		assert.Error(t, err)
		_, _, err = p.run(t, Resource, "list", "entity", "--sig", "ext")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("create entity stores the entities in every output", func(t *testing.T) {
		atoms := pending(t)
		out, _, err := p.runStdin(t, Resource, entityLines(t, atoms[:1]), "create", "entity", "--sig", "ext", "--stdin", "-o", "json")
		require.NoError(t, err)
		assert.Equal(t, cli.Put{Signature: "ext", Stored: 1}, decodeJSON[cli.Put](t, out))
		assert.Len(t, pending(t), 1)

		path := filepath.Join(t.TempDir(), "entities.jsonl")
		require.NoError(t, os.WriteFile(path, []byte(entityLines(t, pending(t))), 0o600))
		assert.Contains(t, run(t, "create", "entity", "--sig", "ext", "--from", path), "Stored the entities of 1 atoms under ext.")
		assert.Empty(t, pending(t))
		assert.Equal(t, []string{"ext"}, idLines(run(t, "create", "entity", "--sig", "ext", "--stdin", "-o", "id")))
	})
	t.Run("create entity refuses a line that does not decode, without --sig or without an input", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, `{"hash": "ab", "spans": [{"start": 3, "end": 1}]}`, "create", "entity", "--sig", "ext", "--stdin")
		assert.ErrorIs(t, err, model.ErrInvalid)
		assert.ErrorContains(t, err, "line 1")
		_, _, err = p.run(t, Resource, "create", "entity", "--sig", "ext")
		assert.ErrorIs(t, err, cli.ErrNoInput)
	})
	t.Run("update entity back to the grammars alone", func(t *testing.T) {
		assert.Contains(t, run(t, "update", "entity", "--sig", ""), "entities of the grammars alone")
		assert.Empty(t, idLines(run(t, "update", "entity", "--sig", "", "-o", "id")))
		_, _, err := p.run(t, Resource, "create", "entity", "--stdin")
		assert.ErrorIs(t, err, model.ErrInvalid, "no extractor in use and no --sig")
	})
}

func TestSigOf(t *testing.T) {
	p := newProject(t, files).index(t)
	sigOf := func(t *testing.T, sig string) (string, error) {
		t.Helper()
		var got string
		res := func(c *cli.CLI) []cli.Command {
			return append(Resource(c), cli.Command{Verb: cli.Get, Kind: "sig", Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err = sigOf(ctx, m, sig)
				return nil, err
			}})
		}
		_, _, err := p.run(t, res, "get", "sig")
		return got, err
	}

	t.Run("a given signature is taken", func(t *testing.T) {
		got, err := sigOf(t, "x")
		require.NoError(t, err)
		assert.Equal(t, "x", got)
	})
	t.Run("none given and none in use is an error", func(t *testing.T) {
		_, err := sigOf(t, "")
		assert.ErrorIs(t, err, errNoSig)
	})
	t.Run("none given is the one in use", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "entity", "--sig", "ext")
		require.NoError(t, err)
		got, err := sigOf(t, "")
		require.NoError(t, err)
		assert.Equal(t, "ext", got)
	})
}

func TestDecodeEntityLine(t *testing.T) {
	t.Run("a line decodes", func(t *testing.T) {
		e, err := decodeEntityLine([]byte(`{"hash": "ab", "spans": [{"start": 0, "end": 3, "label": "person", "score": 0.9}]}`))
		require.NoError(t, err)
		assert.Equal(t, model.Entity{Hash: "ab", Spans: []model.Span{{Start: 0, End: 3, Label: "person", Score: 0.9}}}, e)
	})
	t.Run("no entities are an answer", func(t *testing.T) {
		e, err := decodeEntityLine([]byte(`{"hash": "ab", "spans": []}`))
		require.NoError(t, err)
		assert.Empty(t, e.Spans)
	})
	for name, line := range map[string]string{
		"an unknown field is refused":   `{"hash": "ab", "spans": [], "x": 1}`,
		"a bad hash is refused":         `{"hash": "AB", "spans": []}`,
		"an empty range is refused":     `{"hash": "ab", "spans": [{"start": 2, "end": 2}]}`,
		"a negative start is refused":   `{"hash": "ab", "spans": [{"start": -1, "end": 2}]}`,
		"a long label is refused":       `{"hash": "ab", "spans": [{"start": 0, "end": 2, "label": "` + strings.Repeat("l", maxLabelLen+1) + `"}]}`,
		"a string for spans is refused": `{"hash": "ab", "spans": "x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeEntityLine([]byte(line))
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
	t.Run("too many entities are refused", func(t *testing.T) {
		raw, err := json.Marshal(model.Entity{Hash: "ab", Spans: make([]model.Span, maxSpans+1)})
		require.NoError(t, err)
		_, err = decodeEntityLine(raw)
		assert.ErrorContains(t, err, "4097 entities")
	})
}

func FuzzDecodeEntityLine(f *testing.F) {
	f.Add([]byte(`{"hash": "ab", "spans": [{"start": 0, "end": 3, "label": "person", "score": 0.9}]}`))
	f.Add([]byte(`{"hash": "ab", "spans": null}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		e, err := decodeEntityLine(line)
		if err != nil {
			return
		}
		assert.NoError(t, cli.CheckHash(e.Hash))
		assert.LessOrEqual(t, len(e.Spans), maxSpans, "the entities are bounded")
		for _, s := range e.Spans {
			assert.True(t, s.Start >= 0 && s.End > s.Start, "a range is not empty")
			assert.LessOrEqual(t, len(s.Label), maxLabelLen)
			assert.False(t, math.IsNaN(float64(s.Score)) || math.IsInf(float64(s.Score), 0))
		}
	})
}

func TestExtractor_String(t *testing.T) {
	t.Run("an extractor", func(t *testing.T) {
		assert.Contains(t, (&extractor{Sig: "x"}).String(), "The graph build uses the entities of x")
	})
	t.Run("the grammars alone", func(t *testing.T) {
		assert.Contains(t, (&extractor{}).String(), "the grammars alone")
	})
	t.Run("the one in use", func(t *testing.T) {
		assert.Equal(t, "The graph build uses the entities of x.", (&extractor{Sig: "x", current: true}).String())
	})
}

func TestExtractor_Keys(t *testing.T) {
	t.Run("the signature, none for the grammars", func(t *testing.T) {
		assert.Equal(t, []string{"x"}, (&extractor{Sig: "x"}).Keys())
		assert.Empty(t, (&extractor{}).Keys())
	})
}
