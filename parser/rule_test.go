package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGrammarText(t *testing.T) {
	t.Run("comments and blank lines are skipped", func(t *testing.T) {
		rules := parseGrammarText("// c\n\n   \nA = \"x\"\n")
		assert.Len(t, rules, 1)
		assert.Contains(t, rules, "A")
	})
	t.Run("lines without equals are skipped", func(t *testing.T) {
		assert.Empty(t, parseGrammarText("garbage line\n"))
	})
	t.Run("captures and quoted literals", func(t *testing.T) {
		rules := parseGrammarText("Function = \"func\" Name:Ident \"Signature\" \"BLOCK_START\"\n")
		require.Len(t, rules["Function"], 1)
		assert.Equal(t, "Function", rules["Function"][0].Name)
		assert.Equal(t, []Step{
			{Target: "func"},
			{Capture: "Name", Target: "Ident"},
			{Target: "Signature"},
			{Target: "BLOCK_START"},
		}, rules["Function"][0].Sequence)
	})
	t.Run("a quoted colon is a literal not a capture", func(t *testing.T) {
		rules := parseGrammarText("InnerVar = Name:Ident \":\" \"=\"\n")
		assert.Equal(t, []Step{{Capture: "Name", Target: "Ident"}, {Target: ":"}, {Target: "="}}, rules["InnerVar"][0].Sequence)
	})
	t.Run("repeated rule names accumulate alternatives", func(t *testing.T) {
		rules := parseGrammarText("InnerCall = Target:Ident \"(\"\nInnerCall = Q:Ident \".\" Target:Ident \"(\"\n")
		assert.Len(t, rules["InnerCall"], 2)
	})
	t.Run("Recover with skip_until", func(t *testing.T) {
		rules := parseGrammarText("Recover = skip_until \"func\" \"type\"\n")
		assert.Equal(t, []Step{{Target: "func"}, {Target: "type"}}, rules["Recover"][0].Sequence)
	})
	t.Run("Recover without skip_until", func(t *testing.T) {
		rules := parseGrammarText("Recover = \"func\"\n")
		assert.Equal(t, []Step{{Target: "func"}}, rules["Recover"][0].Sequence)
	})
	t.Run("only the first equals splits", func(t *testing.T) {
		rules := parseGrammarText("Operators = \"=\"\n")
		assert.Equal(t, []Step{{Target: "="}}, rules["Operators"][0].Sequence)
	})
	t.Run("windows line endings", func(t *testing.T) {
		rules := parseGrammarText("A = \"x\"\r\nB = \"y\"\r\n")
		assert.Equal(t, "x", rules["A"][0].Sequence[0].Target)
		assert.Equal(t, "y", rules["B"][0].Sequence[0].Target)
	})
	t.Run("empty rule sequence", func(t *testing.T) {
		rules := parseGrammarText("A =\n")
		require.Len(t, rules["A"], 1)
		assert.Empty(t, rules["A"][0].Sequence)
	})
	t.Run("empty text", func(t *testing.T) {
		assert.Empty(t, parseGrammarText(""))
	})
	t.Run("a lone quote is a literal quote", func(t *testing.T) {
		rules := parseGrammarText("A = \"\nB = X:\"\n")
		assert.Equal(t, []Step{{Target: "\""}}, rules["A"][0].Sequence)
		assert.Equal(t, []Step{{Capture: "X", Target: "\""}}, rules["B"][0].Sequence)
	})
}

func FuzzParseGrammarText(f *testing.F) {
	for _, seed := range []string{
		"// c\n\n   \nA = \"x\"\n",
		"Function = \"func\" Name:Ident \"Signature\" \"BLOCK_START\"\n",
		"InnerVar = Name:Ident \":\" \"=\"\n",
		"Recover = skip_until \"func\" \"type\"\n",
		"A = \"x\"\r\nB = \"y\"\r\n",
		"A = \"\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		rules := parseGrammarText(text)
		alternatives := 0
		for _, rs := range rules {
			alternatives += len(rs)
			for _, r := range rs {
				require.LessOrEqual(t, len(r.Sequence), len(text))
			}
		}
		require.LessOrEqual(t, alternatives, strings.Count(text, "\n")+1)
		// A grammar compiled from any text must not break the engine either.
		eng := &Engine{Grammars: map[string]map[string][]*Rule{".x": rules}}
		_, _, err := eng.ParseChunk("func f(a) {\n  g(a)\n}\nimport \"p\"\n", ".x")
		require.NoError(t, err)
		_, err = eng.ParseImports("import (\n\"p\"\n)\n", ".x")
		require.NoError(t, err)
		eng.CommentStyle(".x")
	})
}
