package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store/local"
)

// declFiles is the project of the declaration tests.
var declFiles = map[string]string{
	"go.mod":       "module demo\n",
	"main.go":      "package main\n\nimport \"demo/lib\"\n\nfunc main() { lib.Helper() }\n",
	"lib/store.go": "package lib\n\n// Half is half a Mem.\ntype Half struct{}\n\n// Get gets.\nfunc (m Mem) Get() int { return 1 }\n\n// Get gets less.\nfunc (h Half) Get() int { return 2 }\n",
	"lib/lib.go":   "package lib\n\n// Helper helps.\nfunc Helper() int {\n\tcount := 1\n\treturn count\n}\n\n// Other is another one.\nfunc Other() {}\n\n// Mem is a type.\ntype Mem struct{}\n",
}

// indexedMiner is a miner on a project of files on store/local, indexed,
// closed when the test ends.
func indexedMiner(t *testing.T, files map[string]string) *miner.Miner {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	m, err := miner.Open(t.Context(), miner.Options{Store: st, CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })
	_, err = m.Index(t.Context(), &model.Index{}, nil)
	require.NoError(t, err)
	return m
}

func TestUpdateLong(t *testing.T) {
	t.Run("names the kind", func(t *testing.T) {
		assert.Contains(t, UpdateLong("type"), "replaces the whole type INCLUDING the doc comment")
	})
}

func TestMoveLong(t *testing.T) {
	t.Run("names the kind", func(t *testing.T) {
		assert.Contains(t, MoveLong("type"), "Removes the type from its file")
	})
}

func TestSourceFlags(t *testing.T) {
	t.Run("--source and --stdin set their variables", func(t *testing.T) {
		var source string
		var stdin bool
		f := pflag.NewFlagSet("", pflag.ContinueOnError)
		SourceFlags(f, &source, &stdin)
		require.NoError(t, f.Parse([]string{"--source", "x", "--stdin"}))
		assert.Equal(t, "x", source)
		assert.True(t, stdin)
	})
}

func TestImpactFlag(t *testing.T) {
	t.Run("--impact sets its variable", func(t *testing.T) {
		var impact bool
		f := pflag.NewFlagSet("", pflag.ContinueOnError)
		ImpactFlag(f, &impact)
		require.NoError(t, f.Parse([]string{"--impact"}))
		assert.True(t, impact)
	})
}

func TestNoContentFlag(t *testing.T) {
	t.Run("--no-content sets its variable", func(t *testing.T) {
		var noContent bool
		f := pflag.NewFlagSet("", pflag.ContinueOnError)
		NoContentFlag(f, &noContent)
		require.NoError(t, f.Parse([]string{"--no-content"}))
		assert.True(t, noContent)
	})
}

func TestMoveFlags(t *testing.T) {
	t.Run("--to and --after set their variables and are required", func(t *testing.T) {
		var to string
		after := -1
		f := pflag.NewFlagSet("", pflag.ContinueOnError)
		MoveFlags(f, &to, &after)
		require.NoError(t, f.Parse([]string{"--to", "a.go", "--after", "0"}))
		assert.Equal(t, "a.go", to)
		assert.Equal(t, 0, after)
		for _, name := range []string{"to", "after"} {
			assert.NotEmpty(t, f.Lookup(name).Annotations, name)
		}
	})
}

func TestLookup(t *testing.T) {
	m := indexedMiner(t, declFiles)
	lookup := func(t *testing.T, ref string) (any, error) {
		t.Helper()
		_, err := m.GetFunction(t.Context(), ref)
		require.Error(t, err)
		return Lookup(t.Context(), m, err, ref, "func")
	}

	t.Run("an ambiguous name is the refs to retry with", func(t *testing.T) {
		got, err := lookup(t, "Get")
		require.NoError(t, err)
		assert.Equal(t, &Ambiguous{Name: "Get", Locations: []string{"lib/store.go:Half.Get", "lib/store.go:Mem.Get"}}, got)
	})
	t.Run("a name that is not there offers the names close to it", func(t *testing.T) {
		_, err := lookup(t, "Helpr")
		assert.ErrorIs(t, err, model.ErrNotFound)
		assert.ErrorContains(t, err, "Did you mean: Helper")
	})
	for _, tt := range []struct {
		name, ref string
		hint      bool
	}{
		{"a path gets the file hint", "lib/lib.go", true},
		{"a file name gets the file hint", "main.go", true},
		{"a bare name does not", "Nothing", false},
		{"a path:Name does not", "lib/lib.go:Nothing", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := lookup(t, tt.ref)
			assert.ErrorIs(t, err, model.ErrNotFound)
			assert.Equal(t, tt.hint, strings.Contains(err.Error(), "looks like a file path"))
		})
	}
	t.Run("another error is returned as it is", func(t *testing.T) {
		boom := errors.New("boom")
		got, err := Lookup(t.Context(), m, boom, "Helper", "func")
		assert.Nil(t, got)
		assert.Equal(t, boom, err)
	})
}

func TestAmbiguous_String(t *testing.T) {
	t.Run("the name and a line per ref", func(t *testing.T) {
		a := &Ambiguous{Name: "Get", Locations: []string{"a.go:Mem.Get", "b.go:Get"}}
		assert.Equal(t, "Get is ambiguous: 2 declarations have this name. Give one of:\n - a.go:Mem.Get\n - b.go:Get\n", a.String())
	})
}

func TestAmbiguous_Keys(t *testing.T) {
	t.Run("the refs", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:Get", "b.go:Get"}, (&Ambiguous{Locations: []string{"a.go:Get", "b.go:Get"}}).Keys())
	})
}

func TestRef(t *testing.T) {
	t.Run("path:Name of a node", func(t *testing.T) {
		assert.Equal(t, "a.go:F", Ref(&model.Node{Name: "F", FilePath: "a.go"}))
	})
	t.Run("no node no ref", func(t *testing.T) {
		assert.Empty(t, Ref(nil))
	})
}

func TestDescribe(t *testing.T) {
	m := indexedMiner(t, declFiles)
	describe := func(t *testing.T, noContent bool) *Declaration {
		t.Helper()
		got, err := Describe(t.Context(), m, &Declaration{Ref: "Helper", Source: "src", Node: &model.Node{Name: "Helper", FilePath: "lib/lib.go"}}, noContent)
		require.NoError(t, err)
		return got
	}

	t.Run("reads the descriptor of the node", func(t *testing.T) {
		d := describe(t, false)
		assert.Equal(t, "Helper helps.", d.Descriptor.Text)
		assert.Equal(t, "src", d.Source)
	})
	t.Run("noContent drops the source", func(t *testing.T) {
		assert.Empty(t, describe(t, true).Source)
	})
}

func TestDeclaration_String(t *testing.T) {
	node := &model.Node{Type: "type", Name: "Mem", FilePath: "a.go", Line: 3, CommentStartLine: 2, CommentEndLine: 2,
		Metadata: map[string]string{"Signature": "struct"},
		Children: []*model.Node{{Type: "field", Name: "v", Metadata: map[string]string{"Type": "int"}}, {Type: "variable", Name: "x"}}}
	t.Run("a declaration with its source does not repeat a comment descriptor", func(t *testing.T) {
		d := &Declaration{Source: "// Mem.\ntype Mem struct{ v int }\n", Node: node, Descriptor: &model.Descriptor{Text: "Mem.", Status: "ok", Source: "comment"}}
		assert.Equal(t, "Found type Mem in a.go:3\n - Signature: struct\n - Content:\n// Mem.\ntype Mem struct{ v int }\n - Children:\n   * Field: v int\n   * variable: x\n", d.String())
	})
	t.Run("without source the descriptor and the comment lines are shown", func(t *testing.T) {
		d := &Declaration{Node: node, Descriptor: &model.Descriptor{Text: "Mem.\nKeeps v.", Status: "stale", Source: "comment"}}
		assert.Contains(t, d.String(), " - Descriptor (stale):\n   Mem.\n   Keeps v.\n - Docstring Lines: 2-2\n")
	})
	t.Run("a stored descriptor is shown next to the source", func(t *testing.T) {
		d := &Declaration{Source: "type Mem struct{}", Node: node, Descriptor: &model.Descriptor{Text: "planned", Status: "stale", Source: "store"}}
		assert.Contains(t, d.String(), " - Descriptor (stale):\n   planned\n")
	})
	t.Run("a missing descriptor says how to write one", func(t *testing.T) {
		d := &Declaration{Source: "type Mem struct{}", Node: node, Descriptor: &model.Descriptor{Status: "missing"}}
		assert.Contains(t, d.String(), " - Descriptor: missing (say what it is for with: "+Self+" update comment a.go:Mem)\n")
	})
}

func TestDeclaration_Keys(t *testing.T) {
	t.Run("the path:Name of the node", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:F"}, (&Declaration{Ref: "F", Node: &model.Node{Name: "F", FilePath: "a.go"}}).Keys())
	})
}

func TestIndent(t *testing.T) {
	t.Run("every line gets the prefix, blank lines no trailing blanks", func(t *testing.T) {
		assert.Equal(t, "  a\n\n  b", indent("a\n\nb", "  "))
	})
}

func TestNewChange(t *testing.T) {
	m := indexedMiner(t, declFiles)

	t.Run("without impact the callers are not read", func(t *testing.T) {
		ch, err := NewChange(t.Context(), m, Delete, "function", "Helper", false)
		require.NoError(t, err)
		assert.Equal(t, &Change{Verb: Delete, Kind: "function", Ref: "Helper"}, ch)
	})
	t.Run("with impact the callers are read first", func(t *testing.T) {
		ch, err := NewChange(t.Context(), m, Delete, "function", "Helper", true)
		require.NoError(t, err)
		assert.Equal(t, []model.Caller{{Name: "main", FilePath: "main.go", Line: 5}}, ch.Impact.Callers)
	})
	t.Run("a path:Name that names nothing is an error", func(t *testing.T) {
		_, err := NewChange(t.Context(), m, Delete, "function", "lib/lib.go:Nope", true)
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestChange_String(t *testing.T) {
	node := &model.Node{Type: "func", Name: "F", FilePath: "a.go", Line: 3}
	t.Run("an update says what and where", func(t *testing.T) {
		assert.Equal(t, "updated function F (a.go:3)\n", (&Change{Verb: Update, Kind: "function", Node: node}).String())
	})
	t.Run("a move says where it is now", func(t *testing.T) {
		after := 0
		moved := &model.Node{Type: "type", Name: "F", FilePath: "b.go", Line: 1}
		assert.Equal(t, "moved type F to b.go:1 (after line 0)\n", (&Change{Verb: Move, Kind: "type", Node: moved, To: "b.go", After: &after}).String())
	})
	t.Run("the impact comes first, framed", func(t *testing.T) {
		ch := &Change{Verb: Delete, Kind: "function", Node: node, Impact: &Callers{Name: "F"}}
		assert.Equal(t, "--- Impact Analysis ---\nFound 0 callers for F:\n-----------------------\ndeleted function F (a.go:3)\n", ch.String())
	})
}

func TestChange_Keys(t *testing.T) {
	node := &model.Node{Name: "F", FilePath: "a.go"}
	t.Run("the declaration as it was", func(t *testing.T) {
		assert.Equal(t, []string{"a.go:F"}, (&Change{Node: node}).Keys())
	})
	t.Run("a moved declaration at its new place", func(t *testing.T) {
		after := 1
		assert.Equal(t, []string{"b.go:F"}, (&Change{Node: &model.Node{Name: "F", FilePath: "b.go"}, To: "b.go", After: &after}).Keys())
	})
}

func TestCallers_String(t *testing.T) {
	t.Run("the target and a line per caller", func(t *testing.T) {
		l := &Callers{Target: &model.Node{Type: "func", Name: "F", FilePath: "a.go", Line: 3}, Name: "F",
			Callers: []model.Caller{{Name: "g", FilePath: "b.go", Line: 1}, {Name: "outside"}}}
		assert.Equal(t, "Target: func F (a.go:3)\nFound 2 callers for F:\n - g (b.go:1)\n - outside\n", l.String())
	})
	t.Run("an interface method says the callers go through the interface", func(t *testing.T) {
		l := &Callers{Name: "Get", Interface: "Store", Implementors: []string{"Mem", "Half"}, Locations: []string{"a.go", "b.go"}}
		assert.Contains(t, l.String(), "Note: Get is declared by interface Store, implemented by Mem, Half")
	})
	t.Run("a name of several files says the callers may belong to any", func(t *testing.T) {
		l := &Callers{Name: "Get", Locations: []string{"a.go", "b.go"}}
		assert.Contains(t, l.String(), "Note: 2 functions are named Get across different files (a.go, b.go)")
	})
}

func TestCallers_Keys(t *testing.T) {
	t.Run("the names of the callers", func(t *testing.T) {
		assert.Equal(t, []string{"g", "h"}, (&Callers{Callers: []model.Caller{{Name: "g"}, {Name: "h"}}}).Keys())
	})
}

func TestNames_Columns(t *testing.T) {
	t.Run("one name column", func(t *testing.T) {
		assert.Equal(t, []string{"name"}, Names{}.Columns())
	})
}

func TestNames_Rows(t *testing.T) {
	t.Run("a row per name", func(t *testing.T) {
		assert.Equal(t, [][]string{{"a"}, {"b"}}, Names{"a", "b"}.Rows())
	})
	t.Run("no names no rows", func(t *testing.T) {
		assert.Empty(t, Names{}.Rows())
	})
}

func TestNames_Keys(t *testing.T) {
	t.Run("the names", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, Names{"a", "b"}.Keys())
	})
}
