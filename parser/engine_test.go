package parser

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewEngine(t *testing.T) {
	t.Run("embedded grammars are loaded", func(t *testing.T) {
		eng, err := NewEngine(nil)
		require.NoError(t, err)
		for _, ext := range []string{".go", ".py", ".c", ".templ"} {
			assert.Contains(t, eng.Grammars, ext)
		}
	})

	t.Run("custom grammar adds an extension", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "x.grammar")
		require.NoError(t, os.WriteFile(path, []byte("Extensions = \".xyz\"\nFunction = \"fn\" Name:Ident \"Signature\" \"BLOCK_START\"\n"), 0o644))
		eng, err := NewEngine([]string{path})
		require.NoError(t, err)
		assert.True(t, eng.Supports(".xyz"))
		nodes, _, err := eng.ParseChunk("fn hello() {\n}\n", ".xyz")
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		assert.Equal(t, "hello", nodes[0].Name)
	})

	t.Run("missing custom grammar file is an error", func(t *testing.T) {
		eng, err := NewEngine([]string{filepath.Join(t.TempDir(), "absent.grammar")})
		assert.Nil(t, eng)
		assert.ErrorContains(t, err, "failed to read custom grammar")
	})

	t.Run("custom grammar without Extensions is ignored", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "n.grammar")
		require.NoError(t, os.WriteFile(path, []byte("Function = \"fn\"\n"), 0o644))
		eng, err := NewEngine([]string{path})
		require.NoError(t, err)
		assert.False(t, eng.Supports(".fn"))
	})
}

func TestEngine_loadRules(t *testing.T) {
	t.Run("registers every extension", func(t *testing.T) {
		eng := &Engine{Grammars: map[string]map[string][]*Rule{}}
		eng.loadRules("Extensions = \".a\" \".b\"\nFunction = \"fn\"\n")
		require.Contains(t, eng.Grammars, ".a")
		require.Contains(t, eng.Grammars, ".b")
		assert.Contains(t, eng.Grammars[".a"], "Function")
	})
	t.Run("no Extensions rule registers nothing", func(t *testing.T) {
		eng := &Engine{Grammars: map[string]map[string][]*Rule{}}
		eng.loadRules("Function = \"fn\"\n")
		assert.Empty(t, eng.Grammars)
	})
	t.Run("empty text registers nothing", func(t *testing.T) {
		eng := &Engine{Grammars: map[string]map[string][]*Rule{}}
		eng.loadRules("")
		assert.Empty(t, eng.Grammars)
	})
}

func TestEngine_Supports(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	t.Run("a loaded grammar", func(t *testing.T) {
		assert.True(t, eng.Supports(".go"))
	})
	t.Run("the dot is part of the extension", func(t *testing.T) {
		assert.False(t, eng.Supports("go"))
	})
	t.Run("an extension no grammar claims", func(t *testing.T) {
		assert.False(t, eng.Supports(".nope"))
		assert.False(t, eng.Supports(""))
	})
	t.Run("an outline grammar is not a code grammar", func(t *testing.T) {
		assert.False(t, eng.Supports(".md"))
	})
}

func TestEngine_TakeProblems(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	t.Run("empty when nothing was parsed", func(t *testing.T) {
		assert.Empty(t, eng.TakeProblems())
	})
	t.Run("returns and forgets", func(t *testing.T) {
		_, _, err := eng.ParseChunk("package p\nvar c = 'ab'\n", ".go")
		require.NoError(t, err)
		first := eng.TakeProblems()
		assert.NotEmpty(t, first)
		assert.Empty(t, eng.TakeProblems(), "a second call has nothing left")
	})
	t.Run("the HTML of a templ file is not a problem", func(t *testing.T) {
		_, _, err := eng.ParseChunk(templSource, ".templ")
		require.NoError(t, err)
		_, err = eng.ParseImports(templSource, ".templ")
		require.NoError(t, err)
		assert.Empty(t, eng.TakeProblems())
	})
}

func TestEngine_noteProblems(t *testing.T) {
	bad := "var c = \x27ab\x27\n"
	t.Run("keeps lexer problems", func(t *testing.T) {
		eng := &Engine{}
		lex := NewLexer(bad, nil)
		require.NotEmpty(t, lex.Problems())
		eng.noteProblems(lex, nil)
		assert.Equal(t, lex.Problems(), eng.problems)
	})
	t.Run("accumulates across calls", func(t *testing.T) {
		eng := &Engine{}
		eng.noteProblems(NewLexer(bad, nil), nil)
		eng.noteProblems(NewLexer(bad, nil), nil)
		assert.Len(t, eng.problems, 2*len(NewLexer(bad, nil).Problems()))
	})
	t.Run("IgnoreLexerProblems suppresses", func(t *testing.T) {
		eng := &Engine{}
		rules := parseGrammarText("Config = IgnoreLexerProblems\n")
		eng.noteProblems(NewLexer(bad, rules), rules)
		assert.Empty(t, eng.problems)
	})
}
