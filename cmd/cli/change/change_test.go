package change

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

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
	p := newProject(t, files)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("get change of a project without history is not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "change", "1")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	p.index(t)
	t.Run("get change of an unknown sequence number names it", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "change", "99")
		assert.ErrorContains(t, err, "#99")
	})
	t.Run("list change without any history is empty", func(t *testing.T) {
		assert.Equal(t, "No changes recorded.\n", run(t, "list", "change"))
		assert.Equal(t, "[]\n", run(t, "list", "change", "-o", "json"))
	})

	var mark int64
	_, _, err := p.run(t, setup(func(ctx context.Context, m *miner.Miner) error {
		if _, err := m.CreateFile(ctx, &model.File{Path: "a.go", Content: "package main\n"}); err != nil {
			return err
		}
		if _, err := m.UpdateFile(ctx, &model.File{Path: "a.go", Content: "package main\n\nfunc A() {}\n"}); err != nil {
			return err
		}
		mk, err := m.CreateMarker(ctx, &model.Marker{Name: "mid"})
		if err != nil {
			return err
		}
		mark = mk.Seq
		_, err = m.CreateFile(ctx, &model.File{Path: "b.go", Content: "package main\n"})
		return err
	}), "update", "setup")
	require.NoError(t, err)

	t.Run("list change lists the changes in every output", func(t *testing.T) {
		listed := decodeJSON[[]change](t, run(t, "list", "change", "-o", "json"))
		require.Len(t, listed, 3)
		assert.Equal(t, []string{"create", "update", "create"}, []string{string(listed[0].Op), string(listed[1].Op), string(listed[2].Op)})
		assert.Equal(t, "package main\n\nfunc A() {}\n", listed[1].NewContent)
		assert.Empty(t, listed[1].Patch, "no diff without --diff")

		ids := idLines(run(t, "list", "change", "-o", "id"))
		assert.Equal(t, []string{strconv.FormatInt(listed[0].Seq, 10), strconv.FormatInt(listed[1].Seq, 10), strconv.FormatInt(listed[2].Seq, 10)}, ids)
		out := run(t, "list", "change")
		assert.Contains(t, out, fmt.Sprintf("#%d  create a.go  (", listed[0].Seq))
		assert.Contains(t, out, "b.go")
	})
	t.Run("list change narrows to a file", func(t *testing.T) {
		assert.Len(t, idLines(run(t, "list", "change", "--file", "a.go", "-o", "id")), 2)
	})
	t.Run("list change since a marker or after a sequence number", func(t *testing.T) {
		since := decodeJSON[[]change](t, run(t, "list", "change", "--since", "mid", "-o", "json"))
		require.Len(t, since, 1)
		assert.Equal(t, "b.go", since[0].Path)
		seq := strconv.FormatInt(mark, 10)
		assert.Equal(t, idLines(run(t, "list", "change", "--since", "mid", "-o", "id")), idLines(run(t, "list", "change", "--since", seq, "-o", "id")))
		assert.Equal(t, idLines(run(t, "list", "change", "--since", "mid", "-o", "id")), idLines(run(t, "list", "change", "--after", seq, "-o", "id")))
	})
	t.Run("list change refuses --since and --after together and an unknown marker", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "list", "change", "--since", "mid", "--after", "1")
		assert.ErrorIs(t, err, model.ErrInvalid)
		_, _, err = p.run(t, Resource, "list", "change", "--since", "nope")
		assert.ErrorIs(t, err, model.ErrNotFound)
		_, _, err = p.run(t, Resource, "list", "change", "--after", "-1")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("list change --diff adds the patches", func(t *testing.T) {
		out := run(t, "list", "change", "--file", "a.go", "--diff")
		assert.Contains(t, out, "+func A() {}")
		listed := decodeJSON[[]change](t, run(t, "list", "change", "--file", "a.go", "--diff", "-o", "json"))
		require.Len(t, listed, 2)
		assert.Equal(t, 2, listed[1].Additions)
		assert.Contains(t, listed[1].Patch, "+func A() {}")
	})
	t.Run("get change shows one change in every output", func(t *testing.T) {
		seq := idLines(run(t, "list", "change", "--file", "a.go", "-o", "id"))[1]
		out := run(t, "get", "change", seq)
		assert.Contains(t, out, "#"+seq+" update a.go\n")
		assert.Contains(t, out, "--- before ---\npackage main\n\n--- after ---\npackage main\n\nfunc A() {}\n")
		ch := decodeJSON[change](t, run(t, "get", "change", seq, "-o", "json"))
		assert.Equal(t, "a.go", ch.Path)
		assert.Equal(t, "package main\n", ch.OldContent)
		assert.Equal(t, []string{seq}, idLines(run(t, "get", "change", seq, "-o", "id")))
	})
	t.Run("get change of no sequence number is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "change", "abc")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("revert change undoes the latest change of a file in every output", func(t *testing.T) {
		seq := idLines(run(t, "list", "change", "--file", "b.go", "-o", "id"))[0]
		assert.Equal(t, "reverted change #"+seq+" to b.go\n", run(t, "revert", "change", seq))
		_, err := p.st.Stat(t.Context(), "b.go")
		assert.ErrorIs(t, err, store.ErrNotFound)

		seq = idLines(run(t, "list", "change", "--file", "a.go", "-o", "id"))[1]
		got := decodeJSON[map[string]any](t, run(t, "revert", "change", seq, "-o", "json"))
		n, _ := strconv.Atoi(seq)
		assert.Equal(t, map[string]any{"reverted": float64(n), "path": "a.go"}, got)
		assert.Equal(t, "package main\n", p.read(t, "a.go"))

		seq = idLines(run(t, "list", "change", "--file", "a.go", "-o", "id"))[2]
		assert.Equal(t, []string{"a.go"}, idLines(run(t, "revert", "change", seq, "-o", "id")))
	})
}

func TestSeqOf(t *testing.T) {
	t.Run("a number is a sequence number", func(t *testing.T) {
		seq, err := seqOf("42")
		require.NoError(t, err)
		assert.Equal(t, int64(42), seq)
	})
	for name, key := range map[string]string{"a word is refused": "abc", "zero is refused": "0", "a negative is refused": "-3"} {
		t.Run(name, func(t *testing.T) {
			_, err := seqOf(key)
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
}

func TestAfterOf(t *testing.T) {
	st, err := local.New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	m, err := miner.Open(t.Context(), miner.Options{Store: st, CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })

	t.Run("without --since it is --after", func(t *testing.T) {
		after, err := afterOf(t.Context(), m, "", 7)
		require.NoError(t, err)
		assert.Equal(t, int64(7), after)
	})
	t.Run("both is refused", func(t *testing.T) {
		_, err := afterOf(t.Context(), m, "mid", 7)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a number of a project without history is not found", func(t *testing.T) {
		_, err := afterOf(t.Context(), m, "12", 0)
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("a marker of a project without history is not found", func(t *testing.T) {
		_, err := afterOf(t.Context(), m, "mid", 0)
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("a marker is the sequence number it names", func(t *testing.T) {
		mk, err := m.CreateMarker(t.Context(), &model.Marker{Name: "mid"})
		require.NoError(t, err)
		after, err := afterOf(t.Context(), m, "mid", 0)
		require.NoError(t, err)
		assert.Equal(t, mk.Seq, after)
	})
}

// at is the time of the changes of the tests below.
var at = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestChange_String(t *testing.T) {
	t.Run("the change with its content before and after", func(t *testing.T) {
		ch := &change{Change: model.Change{Seq: 3, Op: model.OpMove, Path: "a.go", DestPath: "b.go", Timestamp: at, Note: "move file", OldContent: "x", NewContent: "x"}}
		assert.Equal(t, "#3 move a.go -> b.go\n2026-01-02 03:04:05 -- move file\n--- before ---\nx\n--- after ---\nx\n", ch.String())
	})
}

func TestChange_Keys(t *testing.T) {
	t.Run("the sequence number", func(t *testing.T) {
		assert.Equal(t, []string{"3"}, (&change{Change: model.Change{Seq: 3}}).Keys())
	})
}

func TestChangeList_MarshalJSON(t *testing.T) {
	t.Run("the array of the changes", func(t *testing.T) {
		raw, err := changeList{changes: []change{{Change: model.Change{Seq: 1, Op: model.OpCreate, Path: "a.go", Timestamp: at}}}}.MarshalJSON()
		require.NoError(t, err)
		assert.JSONEq(t, `[{"seq": 1, "op": "create", "path": "a.go", "time": "2026-01-02T03:04:05Z", "oldContent": "", "newContent": ""}]`, string(raw))
	})
}

func TestChangeList_String(t *testing.T) {
	l := changeList{changes: []change{
		{Change: model.Change{Seq: 1, Op: model.OpCreate, Path: "a.go", Timestamp: at, Note: "create file"}, Patch: "+x\n"},
		{Change: model.Change{Seq: 2, Op: model.OpMove, Path: "a.go", DestPath: "b.go", Timestamp: at, Note: "move file"}},
	}}
	t.Run("a line per change", func(t *testing.T) {
		assert.Equal(t, "#1  create a.go  (2026-01-02 03:04:05)  create file\n#2  move   a.go -> b.go  (2026-01-02 03:04:05)  move file\n", l.String())
	})
	t.Run("with diff each followed by its patch", func(t *testing.T) {
		l.diff = true
		assert.Contains(t, l.String(), "create file\n+x\n#2")
	})
	t.Run("no changes say so", func(t *testing.T) {
		assert.Equal(t, "No changes recorded.\n", changeList{}.String())
	})
}

func TestChangeList_Keys(t *testing.T) {
	t.Run("the sequence numbers", func(t *testing.T) {
		assert.Equal(t, []string{"1", "2"}, changeList{changes: []change{{Change: model.Change{Seq: 1}}, {Change: model.Change{Seq: 2}}}}.Keys())
	})
}

func TestReverted_String(t *testing.T) {
	t.Run("says which change of which file was undone", func(t *testing.T) {
		assert.Equal(t, "reverted change #4 to a.go", (&reverted{Seq: 4, Path: "a.go"}).String())
	})
}

func TestReverted_Keys(t *testing.T) {
	t.Run("the file", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&reverted{Seq: 4, Path: "a.go"}).Keys())
	})
}
