package folder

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
	"go.mod":         "module demo\n",
	"main.go":        "package main\n\nfunc main() {}\n",
	"lib/lib.go":     "package lib\n\n// Helper helps.\nfunc Helper() int { return 1 }\n",
	"lib/sub/sub.go": "package sub\n",
	"docs/a.md":      "# A\n",
}

func TestResource(t *testing.T) {
	p := newProject(t, files).index(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		out, _, err := p.run(t, Resource, args...)
		require.NoError(t, err)
		return out
	}

	t.Run("create folder prints the new folder in every output", func(t *testing.T) {
		assert.Equal(t, "new/a (0 folders, 0 files)\nlevel struct (inherited), pipeline index default (inherited)\n", run(t, "create", "folder", "new/a"))
		f := decodeJSON[model.Folder](t, run(t, "create", "folder", "new/b", "-o", "json"))
		assert.Equal(t, "new/b", f.Path)
		assert.Equal(t, []string{"new/c"}, idLines(run(t, "create", "folder", "new/c", "-o", "id")))
		_, err := p.st.Stat(t.Context(), "new/b")
		assert.NoError(t, err)
	})
	t.Run("get folder lists its entries in every output", func(t *testing.T) {
		assert.Equal(t, "lib (1 folder, 1 file)\nlevel struct (inherited), pipeline index default (inherited)\n├─ sub/  (1 item)\n└─ lib.go  61 B\n", run(t, "get", "folder", "lib"))
		f := decodeJSON[model.Folder](t, run(t, "get", "folder", "lib", "-o", "json"))
		assert.Equal(t, []model.Entry{{Path: "lib/sub", Dir: true, Items: 1}, {Path: "lib/lib.go", Size: 61}}, f.Entries)
		assert.Equal(t, []string{"lib"}, idLines(run(t, "get", "folder", "lib", "-o", "id")))
	})
	t.Run("get folder without a path is the project root", func(t *testing.T) {
		assert.Equal(t, []string{"."}, idLines(run(t, "get", "folder", "-o", "id")))
		assert.Contains(t, run(t, "get", "folder"), "├─ lib/  (2 items)\n")
	})
	t.Run("get folder -r shows the tree below it in every output", func(t *testing.T) {
		assert.Equal(t, "lib (1 folder, 2 files)\nlevel struct (inherited), pipeline index default (inherited)\n├─ sub/  (1 item)\n│  └─ sub.go  12 B\n└─ lib.go  61 B\n", run(t, "get", "folder", "lib", "-r"))
		f := decodeJSON[model.Folder](t, run(t, "get", "folder", "lib", "--recursive", "-o", "json"))
		assert.Equal(t, []model.Entry{{Path: "lib/sub/sub.go", Size: 12}}, f.Entries[0].Children)
	})
	t.Run("get folder of a missing folder fails", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "get", "folder", "nope")
		assert.Error(t, err)
	})
	t.Run("update folder sets the level and says to index", func(t *testing.T) {
		out := run(t, "update", "folder", "docs", "--level", "embed", "--pipeline", "knowledge")
		assert.Equal(t, "docs: level embed (own), pipeline knowledge (own)\nRun '"+cli.Self+" index .' to apply it; at level embed it reports the atoms that wait for vectors ('"+cli.Self+" list vector --pending --sig <signature>').\n", out)
		f := decodeJSON[model.Folder](t, run(t, "update", "folder", "docs", "--head", "on", "-o", "json"))
		assert.Equal(t, "on", f.Head)
		assert.Equal(t, "embed", f.LevelEffective)
		assert.Equal(t, []string{"docs"}, idLines(run(t, "update", "folder", "docs", "--level", "inherit", "-o", "id")))
	})
	t.Run("update folder seals and opens a folder", func(t *testing.T) {
		assert.Contains(t, run(t, "update", "folder", "lib", "--seal"), "Sealed lib: every command that would change it refuses until "+cli.Self+" update folder lib --open\n")
		_, _, err := p.run(t, Resource, "delete", "folder", "lib")
		assert.Error(t, err, "a sealed folder refuses")
		assert.Contains(t, run(t, "update", "folder", "lib", "--open"), "Opened lib\n")
		assert.Contains(t, run(t, "update", "folder", "lib", "--inherit"), "lib now follows the seal of its folder\n")
	})
	t.Run("update folder with two seals is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "folder", "lib", "--seal", "--open")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("update folder without an attribute is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "update", "folder", "lib")
		assert.Error(t, err)
	})
	t.Run("list folder lists the folders with attributes in every output", func(t *testing.T) {
		run(t, "update", "folder", "docs", "--level", "ents")
		assert.Equal(t, "PATH  LEVEL       PIPELINE         SEAL  HEAD\ndocs  ents (own)  knowledge (own)        on\n", run(t, "list", "folder", "--own"))
		assert.Equal(t, []string{"docs"}, idLines(run(t, "list", "folder", "--own", "-o", "id")))
		listed := decodeJSON[[]model.Folder](t, run(t, "list", "folder", "--root", "docs", "-o", "json"))
		require.NotEmpty(t, listed)
		assert.Equal(t, "docs", listed[0].Path)
	})
	t.Run("move folder renames it in every output", func(t *testing.T) {
		assert.Equal(t, "moved folder new/a to new/d\n", run(t, "move", "folder", "new/a", "--to", "new/d"))
		m := decodeJSON[map[string]any](t, run(t, "move", "folder", "new/d", "--to", "new/e", "-o", "json"))
		assert.Equal(t, map[string]any{"from": "new/d", "to": "new/e"}, m)
		assert.Equal(t, []string{"new/f"}, idLines(run(t, "move", "folder", "new/e", "--to", "new/f", "-o", "id")))
	})
	t.Run("move folder without --to is refused", func(t *testing.T) {
		_, _, err := p.run(t, Resource, "move", "folder", "new/f")
		assert.ErrorContains(t, err, `"to" not set`)
	})
	t.Run("copy folder copies everything in it", func(t *testing.T) {
		assert.Equal(t, "copied folder lib to lib2\n", run(t, "copy", "folder", "lib", "--to", "lib2"))
		assert.Equal(t, files["lib/sub/sub.go"], p.read(t, "lib2/sub/sub.go"))
		_, _, err := p.run(t, Resource, "copy", "folder", "lib", "--to", "lib2")
		assert.Error(t, err, "the destination is there")
		assert.Equal(t, []string{"lib2"}, idLines(run(t, "copy", "folder", "lib", "--to", "lib2", "--force", "-o", "id")))
	})
	t.Run("delete folder prints what was done in every output", func(t *testing.T) {
		assert.Equal(t, "deleted folder lib2\n", run(t, "delete", "folder", "lib2"))
		assert.Equal(t, cli.Done{Verb: cli.Delete, Kind: "folder", Key: "new/b"}, decodeJSON[cli.Done](t, run(t, "delete", "folder", "new/b", "-o", "json")))
		assert.Equal(t, []string{"new/c"}, idLines(run(t, "delete", "folder", "new/c", "-o", "id")))
		_, err := p.st.Stat(t.Context(), "lib2/lib.go")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestSealOf(t *testing.T) {
	tests := []struct {
		name                string
		seal, open, inherit bool
		want                string
	}{
		{name: "none leaves the seal", want: ""},
		{name: "seal", seal: true, want: model.SealSealed},
		{name: "open", open: true, want: model.SealOpen},
		{name: "inherit", inherit: true, want: model.SealInherit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sealOf(tt.seal, tt.open, tt.inherit)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	t.Run("two at once are refused", func(t *testing.T) {
		_, err := sealOf(true, false, true)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestShown(t *testing.T) {
	t.Run("the root is a dot", func(t *testing.T) {
		assert.Equal(t, ".", shown(""))
	})
	t.Run("a folder is its path", func(t *testing.T) {
		assert.Equal(t, "lib", shown("lib"))
	})
}

func TestAttrs(t *testing.T) {
	t.Run("no workspace no attributes", func(t *testing.T) {
		assert.Empty(t, attrs(model.Folder{Path: "lib"}))
	})
	t.Run("inherited values and the index default pipeline", func(t *testing.T) {
		assert.Equal(t, "level struct (inherited), pipeline index default (inherited)", attrs(model.Folder{LevelEffective: "struct"}))
	})
	t.Run("own values, seal and head", func(t *testing.T) {
		f := model.Folder{Level: "embed", LevelEffective: "embed", Pipeline: "code", PipelineEffective: "code", Seal: "sealed", Head: "on"}
		assert.Equal(t, "level embed (own), pipeline code (own), seal sealed, head on", attrs(f))
	})
}

func TestOrigin(t *testing.T) {
	t.Run("an own value", func(t *testing.T) {
		assert.Equal(t, "own", origin("embed"))
	})
	t.Run("no own value is inherited", func(t *testing.T) {
		assert.Equal(t, "inherited", origin(""))
	})
}

func TestFolder_String(t *testing.T) {
	t.Run("folders first, then files, as a tree", func(t *testing.T) {
		f := &folder{Path: "lib", Entries: []model.Entry{{Path: "lib/a", Dir: true, Items: 2}, {Path: "lib/b.go", Size: 2048}}}
		assert.Equal(t, "lib (1 folder, 1 file)\n├─ a/  (2 items)\n└─ b.go  2.0 KB\n", f.String())
	})
	t.Run("an empty root", func(t *testing.T) {
		assert.Equal(t, ". (0 folders, 0 files)\n", (&folder{}).String())
	})
}

func TestCountTree(t *testing.T) {
	t.Run("the folders and files of the whole tree", func(t *testing.T) {
		d, f := countTree([]model.Entry{{Dir: true, Children: []model.Entry{{Dir: true}, {Path: "a"}}}, {Path: "b"}})
		assert.Equal(t, 2, d)
		assert.Equal(t, 2, f)
	})
}

func TestWriteTree(t *testing.T) {
	t.Run("children are indented below their folder, a skipped folder says so", func(t *testing.T) {
		var sb strings.Builder
		writeTree(&sb, []model.Entry{
			{Path: "a", Dir: true, Items: 1, Children: []model.Entry{{Path: "a/x.go", Size: 3}}},
			{Path: "node_modules", Dir: true, Items: 7, Skipped: true},
		}, "")
		assert.Equal(t, "├─ a/  (1 item)\n│  └─ x.go  3 B\n└─ node_modules/  (7 items, not descended into: --all)\n", sb.String())
	})
}

func TestFolder_Keys(t *testing.T) {
	t.Run("the path", func(t *testing.T) {
		assert.Equal(t, []string{"lib"}, (&folder{Path: "lib"}).Keys())
	})
}

func TestUpdated_String(t *testing.T) {
	t.Run("a seal without a workspace is one line", func(t *testing.T) {
		assert.Equal(t, "Opened lib\n", (&updated{folder: &folder{Path: "lib"}, seal: model.SealOpen}).String())
	})
	t.Run("the attributes and the index hint", func(t *testing.T) {
		u := &updated{folder: &folder{Path: "", Level: "embed", LevelEffective: "embed"}, reindex: true}
		got := u.String()
		assert.Contains(t, got, ".: level embed (own), pipeline index default (inherited)\n")
		assert.Contains(t, got, "Run '"+cli.Self+" index .' to apply it")
	})
}

func TestFolderList_Columns(t *testing.T) {
	t.Run("path and the attributes", func(t *testing.T) {
		assert.Equal(t, []string{"path", "level", "pipeline", "seal", "head"}, folderList{}.Columns())
	})
}

func TestFolderList_Rows(t *testing.T) {
	t.Run("a row per folder, own values marked", func(t *testing.T) {
		l := folderList{{Path: "", LevelEffective: "struct", PipelineEffective: "code"}, {Path: "docs", Level: "embed", LevelEffective: "embed", Seal: "sealed"}}
		assert.Equal(t, [][]string{{".", "struct", "code", "", ""}, {"docs", "embed (own)", "", "sealed", ""}}, l.Rows())
	})
	t.Run("no folders no rows", func(t *testing.T) {
		assert.Empty(t, folderList{}.Rows())
	})
}

func TestFolderList_Keys(t *testing.T) {
	t.Run("the paths in order", func(t *testing.T) {
		assert.Equal(t, []string{".", "docs"}, folderList{{Path: ""}, {Path: "docs"}}.Keys())
	})
}

func TestOwnMark(t *testing.T) {
	t.Run("an own value is marked", func(t *testing.T) {
		assert.Equal(t, "embed (own)", ownMark("embed", "embed"))
	})
	t.Run("an inherited value is not", func(t *testing.T) {
		assert.Equal(t, "struct", ownMark("struct", ""))
	})
}

func TestMoved_String(t *testing.T) {
	t.Run("a move without references is one line", func(t *testing.T) {
		assert.Equal(t, "moved folder a to b\n", (&moved{Verb: cli.Move, From: "a", To: "b"}).String())
	})
	t.Run("the rewritten references are listed", func(t *testing.T) {
		got := (&moved{Verb: cli.Move, From: "a", To: "b", Rewritten: []string{"c.ts"}}).String()
		assert.Equal(t, "moved folder a to b\nupdated the references to it in 1 file(s):\n  c.ts\n", got)
	})
}

func TestMoved_Keys(t *testing.T) {
	t.Run("the destination", func(t *testing.T) {
		assert.Equal(t, []string{"b"}, (&moved{From: "a", To: "b"}).Keys())
	})
}

func TestPlural(t *testing.T) {
	t.Run("one has none", func(t *testing.T) {
		assert.Empty(t, plural(1))
	})
	t.Run("other counts have an s", func(t *testing.T) {
		assert.Equal(t, "s", plural(0))
		assert.Equal(t, "s", plural(2))
	})
}

func TestHumanSize(t *testing.T) {
	tests := []struct {
		name string
		in   int64
		want string
	}{
		{"bytes", 58, "58 B"},
		{"kilobytes", 1536, "1.5 KB"},
		{"megabytes", 3 << 20, "3.0 MB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, humanSize(tt.in))
		})
	}
}
