package file

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	"main.go":    "package main\n\nimport \"demo/lib\"\n\nfunc main() { lib.Helper() }\n",
	"lib/lib.go": "package lib\n\n// Helper helps.\nfunc Helper() int { return 1 }\n",
}

// lines is a text of n numbered lines.
func lines(n int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	return sb.String()
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("create file prints the file in every output", func(t *testing.T) {
		out := run(t, "create", "file", "a.go", "--content", "package main\n")
		assert.Equal(t, "PATH  SIZE  SEAL\na.go  13    \n", out)
		assert.Equal(t, "package main\n", p.read(t, "a.go"))

		f := decodeJSON[model.File](t, run(t, "create", "file", "b.go", "--content", "package main\n", "-o", "json"))
		assert.Equal(t, model.File{Path: "b.go", Content: "package main\n", Size: 13, Describable: true}, f)
		assert.Equal(t, []string{"c.go"}, idLines(run(t, "create", "file", "c.go", "-o", "id")))
	})
	t.Run("create file reads the content from stdin", func(t *testing.T) {
		_, _, err := p.runStdin(t, Resource, "package lib\n", "create", "file", "lib/in.go", "--stdin")
		require.NoError(t, err)
		assert.Equal(t, "package lib\n", p.read(t, "lib/in.go"))
	})
	t.Run("create file refuses a file that is there unless forced", func(t *testing.T) {
		_, stderr, err := p.run(t, Resource, "create", "file", "main.go", "--content", "x")
		require.Error(t, err)
		assert.Contains(t, stderr, "Error:")
		assert.Equal(t, 1, strings.Count(stderr, "Error:"), "the error is printed once")
		run(t, "create", "file", "go.mod", "--content", "module demo\n", "--force")
	})
	t.Run("a write that does not parse is applied and reported on stderr", func(t *testing.T) {
		out, stderr, err := p.run(t, Resource, "create", "file", "bad.go", "--content", "package main\n\nfunc x() { y := \"oops }\n", "-o", "id")
		require.NoError(t, err)
		assert.Equal(t, "bad.go\n", out, "stdout stays the result")
		assert.Contains(t, stderr, "The edit was applied, but bad.go does not parse cleanly now:")
	})
	t.Run("update file replaces the content", func(t *testing.T) {
		run(t, "update", "file", "a.go", "--content", "package main\n\nfunc A() {}\n")
		assert.Equal(t, "package main\n\nfunc A() {}\n", p.read(t, "a.go"))
	})
	t.Run("update file seals and opens a file the index knows", func(t *testing.T) {
		f := decodeJSON[model.File](t, run(t, "update", "file", "main.go", "--seal", "-o", "json"))
		assert.Equal(t, model.SealSealed, f.Seal)
		_, _, err := p.run(t, Resource, "update", "file", "main.go", "--content", "x")
		assert.Error(t, err, "a sealed file refuses")
		run(t, "update", "file", "main.go", "--open")
		run(t, "update", "file", "main.go", "--content", files["main.go"])
	})
	t.Run("update file without content is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "file", "a.go")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("get file prints a numbered window in every output", func(t *testing.T) {
		out := run(t, "get", "file", "lib/lib.go")
		assert.Equal(t, "--- File: lib/lib.go (lines 1-4 of 4) ---\n1 | package lib\n2 | \n3 | // Helper helps.\n4 | func Helper() int { return 1 }\n--- end of file (4 lines) ---\n", out)
		assert.Contains(t, run(t, "get", "file", "lib/lib.go", "--raw"), "\npackage lib\n")

		w := decodeJSON[map[string]any](t, run(t, "get", "file", "lib/lib.go", "--from", "3", "-o", "json"))
		assert.Equal(t, map[string]any{"path": "lib/lib.go", "content": "// Helper helps.\nfunc Helper() int { return 1 }", "from": 3.0, "to": 4.0, "total": 4.0}, w)
		assert.Equal(t, []string{"lib/lib.go"}, idLines(run(t, "get", "file", "lib/lib.go", "-o", "id")))
	})
	t.Run("get file past the end says where the last window starts", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "file", "lib/lib.go", "--from", "9")
		assert.ErrorContains(t, err, "get file lib/lib.go --from 1")
	})
	t.Run("get file of a missing file is not found", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "file", "nope.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("list file lists a folder in every output", func(t *testing.T) {
		out := run(t, "list", "file", "--folder", "lib")
		assert.Contains(t, out, "PATH")
		assert.Contains(t, out, "lib/lib.go")
		assert.Equal(t, []string{"lib/in.go", "lib/lib.go"}, idLines(run(t, "list", "file", "--folder", "lib", "-o", "id")))
		listed := decodeJSON[[]model.File](t, run(t, "list", "file", "-r", "-o", "json"))
		var paths []string
		for _, f := range listed {
			paths = append(paths, f.Path)
		}
		assert.Contains(t, paths, "lib/lib.go")
		assert.NotContains(t, paths, ".miner/index.gob.index", "the data folder is left out")
	})
	t.Run("move file renames it in every output", func(t *testing.T) {
		assert.Equal(t, "moved file c.go to d.go\n", run(t, "move", "file", "c.go", "--to", "d.go"))
		m := decodeJSON[map[string]any](t, run(t, "move", "file", "d.go", "--to", "e.go", "-o", "json"))
		assert.Equal(t, map[string]any{"from": "d.go", "to": "e.go"}, m)
		assert.Equal(t, []string{"f.go"}, idLines(run(t, "move", "file", "e.go", "--to", "f.go", "-o", "id")))
		_, err := p.st.Stat(t.Context(), "f.go")
		assert.NoError(t, err)
	})
	t.Run("move file without --to is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "move", "file", "f.go")
		assert.ErrorContains(t, err, `"to" not set`)
	})
	t.Run("copy file copies it and --force replaces the destination", func(t *testing.T) {
		assert.Equal(t, "copied file f.go to g.go\n", run(t, "copy", "file", "f.go", "--to", "g.go"))
		_, _, err := p.run(t, Resource, "copy", "file", "a.go", "--to", "g.go")
		assert.Error(t, err)
		run(t, "copy", "file", "a.go", "--to", "g.go", "--force")
		assert.Equal(t, p.read(t, "a.go"), p.read(t, "g.go"))
	})
	t.Run("delete file prints what was done in every output", func(t *testing.T) {
		assert.Equal(t, "deleted file g.go\n", run(t, "delete", "file", "g.go"))
		assert.Equal(t, cli.Done{Verb: cli.Delete, Kind: "file", Key: "f.go"}, decodeJSON[cli.Done](t, run(t, "delete", "file", "f.go", "-o", "json")))
		assert.Equal(t, []string{"b.go"}, idLines(run(t, "delete", "file", "b.go", "-o", "id")))
		_, err := p.st.Stat(t.Context(), "b.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestUpdateOf(t *testing.T) {
	c := cli.New(strings.NewReader("from stdin"), nil, nil)
	tests := []struct {
		name                            string
		content                         string
		stdin, seal, open, contentGiven bool
		want                            *model.File
		wantErr                         bool
	}{
		{name: "content as given", content: "x", contentGiven: true, want: &model.File{Path: "a.go", Content: "x"}},
		{name: "empty content given empties the file", contentGiven: true, want: &model.File{Path: "a.go"}},
		{name: "stdin", stdin: true, want: &model.File{Path: "a.go", Content: "from stdin"}},
		{name: "seal", seal: true, want: &model.File{Path: "a.go", Seal: model.SealSealed}},
		{name: "open", open: true, want: &model.File{Path: "a.go", Seal: model.SealOpen}},
		{name: "seal and open together", seal: true, open: true, wantErr: true},
		{name: "a seal with content", seal: true, contentGiven: true, wantErr: true},
		{name: "nothing to do", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := updateOf(c, "a.go", tt.content, tt.stdin, tt.seal, tt.open, tt.contentGiven)
			if tt.wantErr {
				assert.ErrorIs(t, err, model.ErrInvalid)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFile_Columns(t *testing.T) {
	t.Run("path, size and seal", func(t *testing.T) {
		assert.Equal(t, []string{"path", "size", "seal"}, (&file{}).Columns())
	})
}

func TestFile_Rows(t *testing.T) {
	t.Run("one row", func(t *testing.T) {
		assert.Equal(t, [][]string{{"a.go", "3", "sealed"}}, (&file{Path: "a.go", Size: 3, Seal: "sealed"}).Rows())
	})
}

func TestFile_Keys(t *testing.T) {
	t.Run("the path", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, (&file{Path: "a.go"}).Keys())
	})
}

func TestFileList_Columns(t *testing.T) {
	t.Run("path, size and describable", func(t *testing.T) {
		assert.Equal(t, []string{"path", "size", "describable"}, fileList{}.Columns())
	})
}

func TestFileList_Rows(t *testing.T) {
	t.Run("a row per file", func(t *testing.T) {
		l := fileList{{Path: "a.go", Size: 1, Describable: true}, {Path: "b.bin", Size: 2}}
		assert.Equal(t, [][]string{{"a.go", "1", "true"}, {"b.bin", "2", "false"}}, l.Rows())
	})
	t.Run("no files no rows", func(t *testing.T) {
		assert.Empty(t, fileList{}.Rows())
	})
}

func TestFileList_Keys(t *testing.T) {
	t.Run("the paths in order", func(t *testing.T) {
		assert.Equal(t, []string{"a.go", "b.go"}, fileList{{Path: "a.go"}, {Path: "b.go"}}.Keys())
	})
}

func TestMoved_String(t *testing.T) {
	t.Run("a move without references is one line", func(t *testing.T) {
		assert.Equal(t, "moved file a.go to b.go\n", (&moved{Verb: cli.Move, From: "a.go", To: "b.go"}).String())
	})
	t.Run("the rewritten references are listed", func(t *testing.T) {
		got := (&moved{Verb: cli.Move, From: "a.go", To: "b.go", Rewritten: []string{"c.ts"}}).String()
		assert.Equal(t, "moved file a.go to b.go\nupdated the references to it in 1 file(s):\n  c.ts\n", got)
	})
}

func TestMoved_Keys(t *testing.T) {
	t.Run("the destination", func(t *testing.T) {
		assert.Equal(t, []string{"b.go"}, (&moved{From: "a.go", To: "b.go"}).Keys())
	})
}

func TestWindowOf(t *testing.T) {
	tests := []struct {
		name                  string
		in                    string
		from, limit           int
		wantFrom, wantTo, all int
		wantNext              bool
	}{
		{"a short file is shown whole", "a\nb\n", 0, 0, 1, 2, 2, false},
		{"a long file is cut at the default limit", lines(300), 0, 0, 1, defaultLimit, 300, true},
		{"from and limit pick the window", lines(50), 10, 5, 10, 14, 50, true},
		{"the last window has no next", lines(50), 40, 0, 40, 50, 50, false},
		{"a negative from is the top", lines(3), -5, 0, 1, 3, 3, false},
		{"from past the end shows nothing", lines(3), 10, 0, 10, 9, 3, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := windowOf("a.txt", tt.in, tt.from, tt.limit)
			assert.Equal(t, tt.wantFrom, w.From)
			assert.Equal(t, tt.wantTo, w.To)
			assert.Equal(t, tt.all, w.Total)
			assert.Equal(t, tt.wantNext, w.Next != "")
		})
	}
	t.Run("an empty file has no lines", func(t *testing.T) {
		w := windowOf("a.txt", "", 0, 0)
		assert.Zero(t, w.Total)
		assert.Empty(t, w.Content)
	})
	t.Run("long lines cut the window by size, but one line is always shown", func(t *testing.T) {
		long := strings.Repeat("x", 2000)
		assert.Equal(t, 1, windowOf("a.txt", long+"\n"+long+"\n", 0, 100).To)
		assert.Equal(t, 1, windowOf("a.txt", strings.Repeat("y", 20000), 0, 0).To)
	})
	t.Run("the next command reads on where the window ends", func(t *testing.T) {
		assert.Equal(t, cli.Self+" get file a.txt --from 121 --limit 120", windowOf("a.txt", lines(300), 0, 0).Next)
	})
}

func TestWindow_String(t *testing.T) {
	t.Run("the lines are numbered to the width of the file", func(t *testing.T) {
		got := windowOf("a.txt", lines(12), 9, 2).String()
		assert.Contains(t, got, "--- File: a.txt (lines 9-10 of 12) ---\n 9 | line 9\n10 | line 10\n")
		assert.Contains(t, got, "--- more: 2 lines left. Next: "+cli.Self+" get file a.txt --from 11")
	})
	t.Run("raw leaves the numbers out", func(t *testing.T) {
		w := windowOf("a.txt", "a\nb\n", 0, 0)
		w.raw = true
		assert.Equal(t, "--- File: a.txt (lines 1-2 of 2) ---\na\nb\n--- end of file (2 lines) ---\n", w.String())
	})
	t.Run("an empty file says so", func(t *testing.T) {
		assert.Equal(t, "--- File: a.txt (empty) ---\n", windowOf("a.txt", "", 0, 0).String())
	})
}

func TestWindow_Keys(t *testing.T) {
	t.Run("the path", func(t *testing.T) {
		assert.Equal(t, []string{"a.txt"}, windowOf("a.txt", "", 0, 0).Keys())
	})
}
