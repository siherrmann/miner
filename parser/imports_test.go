package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngine_ParseImports(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	t.Run("go imports", parseImportsGo)
	t.Run("templ imports", parseImportsTempl)

	t.Run("unsupported extension", func(t *testing.T) {
		imps, err := eng.ParseImports("import x", ".nope")
		assert.ErrorContains(t, err, "unsupported file extension")
		assert.ErrorAs(t, err, new(ErrUnsupportedExtension))
		assert.Nil(t, imps)
	})
	t.Run("language without ImportStyle yields none", func(t *testing.T) {
		plain := &Engine{Grammars: map[string]map[string][]*Rule{".x": parseGrammarText("Extensions = \".x\"\n")}}
		imps, err := plain.ParseImports("import \"os\"\n", ".x")
		require.NoError(t, err)
		assert.Empty(t, imps)
	})
	t.Run("line numbers are reported", func(t *testing.T) {
		imps, err := eng.ParseImports("package p\n\nimport \"fmt\"\n", ".go")
		require.NoError(t, err)
		require.Len(t, imps, 1)
		assert.Equal(t, "fmt", imps[0].Path)
		assert.Equal(t, 3, imps[0].Line)
	})
}

func TestEngine_parseGoStyleImports(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)
	rules := eng.Grammars[".go"]
	parse := func(src string) []string {
		var out []string
		for _, i := range eng.parseGoStyleImports(NewLexer(src, rules), rules) {
			out = append(out, i.Alias+"="+i.Path)
		}
		return out
	}

	t.Run("single and aliased", func(t *testing.T) {
		assert.Equal(t, []string{"=fmt", "b=bytes"}, parse("import \"fmt\"\nimport b \"bytes\"\n"))
	})
	t.Run("grouped block", func(t *testing.T) {
		assert.Equal(t, []string{"=a", "x=b"}, parse("import (\n\"a\"\nx \"b\"\n)\n"))
	})
	t.Run("no import keyword", func(t *testing.T) {
		assert.Empty(t, parse("func f() {}\n"))
	})
	t.Run("unterminated block terminates", func(t *testing.T) {
		assert.Equal(t, []string{"=a"}, parse("import (\n\"a\"\n"))
	})
	t.Run("malformed entry is skipped", func(t *testing.T) {
		assert.Equal(t, []string{"=a"}, parse("import (\n123\n\"a\"\n)\n"))
	})
	t.Run("empty input", func(t *testing.T) {
		assert.Empty(t, parse(""))
	})
}

func TestStripQuotes(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"double", `"fmt"`, "fmt"},
		{"single", `'x'`, "x"},
		{"backtick", "`raw`", "raw"},
		{"mismatched", `"abc'`, `"abc'`},
		{"unquoted", "abc", "abc"},
		{"one char", `"`, `"`},
		{"empty", "", ""},
		{"empty quoted", `""`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stripQuotes(tc.in))
		})
	}
}

func parseImportsGo(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err, "Engine must initialize")

	t.Run("single_line", func(t *testing.T) {
		imports, err := eng.ParseImports(`
import "fmt"

func main() {}
`, ".go")
		require.NoError(t, err)
		require.Len(t, imports, 1)
		assert.Equal(t, "", imports[0].Alias)
		assert.Equal(t, "fmt", imports[0].Path)
	})

	t.Run("single_line_aliased", func(t *testing.T) {
		imports, err := eng.ParseImports(`
import f "fmt"
`, ".go")
		require.NoError(t, err)
		require.Len(t, imports, 1)
		assert.Equal(t, "f", imports[0].Alias)
		assert.Equal(t, "fmt", imports[0].Path)
	})

	t.Run("grouped_bare_and_aliased", func(t *testing.T) {
		imports, err := eng.ParseImports(`
import (
	"fmt"
	b "bytes"
	"myproject/internal/util"
)

func main() {}
`, ".go")
		require.NoError(t, err)
		require.Len(t, imports, 3)

		byPath := make(map[string]string, len(imports)) // path -> alias
		for _, imp := range imports {
			byPath[imp.Path] = imp.Alias
		}
		assert.Equal(t, "", byPath["fmt"])
		assert.Equal(t, "b", byPath["bytes"])
		assert.Equal(t, "", byPath["myproject/internal/util"])
	})

	t.Run("no_imports", func(t *testing.T) {
		imports, err := eng.ParseImports(`
func main() {}
`, ".go")
		require.NoError(t, err)
		assert.Empty(t, imports)
	})
}

func parseImportsTempl(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)
	imps, err := eng.ParseImports(templSource, ".templ")
	require.NoError(t, err)
	var paths []string
	for _, i := range imps {
		paths = append(paths, i.Path)
	}
	assert.ElementsMatch(t, []string{"fmt", "coder/ui"}, paths)
}

func FuzzEngine_ParseImports(f *testing.F) {
	eng, err := NewEngine(nil)
	require.NoError(f, err)
	for _, seed := range []string{"package p\n\nimport \"fmt\"\n", "import (\n\"a\"\nx \"b\"\n)\n", "import (\n\"a\"\n", "import (\n123\n\"a\"\n)\n", templSource} {
		f.Add(seed, ".go")
	}
	f.Add(templSource, ".templ")
	f.Fuzz(func(t *testing.T, src, ext string) {
		imps, err := eng.ParseImports(src, ext)
		if err != nil {
			return
		}
		lines := strings.Count(src, "\n") + 1
		require.LessOrEqual(t, len(imps), len(src))
		for _, i := range imps {
			require.LessOrEqual(t, len(i.Path), len(src))
			require.True(t, 1 <= i.Line && i.Line <= lines, "line %d of %d", i.Line, lines)
		}
		eng.TakeProblems()
	})
}
