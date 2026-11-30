package parser

import (
	"strings"
	"testing"
	"text/scanner"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngine_ParseChunk(t *testing.T) {
	engine, err := NewEngine(nil)
	require.NoError(t, err, "failed to initialize engine")

	t.Run("IslandParsing", func(t *testing.T) {
		codeChunk := `
package main

// Broken function that misses closing bracket
func BrokenFunction() {
	return 42

// Valid struct
type User struct {
	Name string
}

// Valid function
func ValidFunction() {
	return 0
}
`
		nodes, _, err := engine.ParseChunk(codeChunk, ".go")
		require.NoError(t, err)
		require.Len(t, nodes, 2)

		assert.Equal(t, "type", nodes[0].Type)
		assert.Equal(t, "User", nodes[0].Name)

		assert.Equal(t, "func", nodes[1].Type)
		assert.Equal(t, "ValidFunction", nodes[1].Name)
	})

	t.Run("CallGraph", func(t *testing.T) {
		codeChunk := `
func CalculateTotal() {
	tax := GetTaxRate()
	amount := CalculateBase()
	
	if amount > 0 {
		ProcessPayment(amount)
	}
}
`
		nodes, edges, err := engine.ParseChunk(codeChunk, ".go")
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		assert.Equal(t, "CalculateTotal", nodes[0].Name)

		require.Len(t, edges, 3)

		expectedCalls := map[string]bool{
			"GetTaxRate":     false,
			"CalculateBase":  false,
			"ProcessPayment": false,
		}

		for _, edge := range edges {
			assert.Equal(t, "calls", edge.Type)
			assert.Equal(t, "CalculateTotal", edge.Source)

			if _, ok := expectedCalls[edge.Target]; ok {
				expectedCalls[edge.Target] = true
			} else {
				assert.Failf(t, "unexpected call", "unexpected call to %s", edge.Target)
			}
		}

		for call, found := range expectedCalls {
			assert.True(t, found, "expected call to %s was not found", call)
		}
	})

	t.Run("StructMethods", func(t *testing.T) {
		codeChunk := `
type User struct {
	Name string
}

func (u *User) GetName() {
	return 0
}
`
		nodes, _, err := engine.ParseChunk(codeChunk, ".go")
		require.NoError(t, err)
		require.Len(t, nodes, 2)

		assert.Equal(t, "type", nodes[0].Type)
		assert.Equal(t, "User", nodes[0].Name)

		assert.Equal(t, "func", nodes[1].Type)
		assert.Equal(t, "GetName", nodes[1].Name)
		assert.Equal(t, "User", nodes[1].Scope)
	})

	t.Run("NestedBlocks", func(t *testing.T) {
		codeChunk := `
func ComplexFunc() {
	if true {
		count := 1
		for i := 0; i < 10; i++ {
			count = count + i
		}
	}
	Helper()
}
`
		nodes, edges, err := engine.ParseChunk(codeChunk, ".go")
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		assert.Equal(t, "ComplexFunc", nodes[0].Name)

		var countVarFound bool
		for _, child := range nodes[0].Children {
			if child.Type == "variable" && child.Name == "count" {
				countVarFound = true
			}
		}
		assert.True(t, countVarFound, "expected variable 'count' to be extracted from inner block")

		var helperEdgeFound bool
		for _, edge := range edges {
			if edge.Source == "ComplexFunc" && edge.Target == "Helper" && edge.Type == "calls" {
				helperEdgeFound = true
			}
		}
		assert.True(t, helperEdgeFound, "expected edge to 'Helper' to be extracted after inner blocks")
	})

	t.Run("UnsupportedExtension", func(t *testing.T) {
		nodes, edges, err := engine.ParseChunk("func f() {}", ".nope")
		require.Error(t, err)
		assert.ErrorContains(t, err, "unsupported file extension")
		assert.ErrorAs(t, err, new(ErrUnsupportedExtension))
		assert.Nil(t, nodes)
		assert.Nil(t, edges)
	})

	t.Run("EmptyText", func(t *testing.T) {
		nodes, edges, err := engine.ParseChunk("", ".go")
		require.NoError(t, err)
		assert.Empty(t, nodes)
		assert.Empty(t, edges)
	})

	// Per-language grammar scenarios (moved from the former grammar/ test files).
	t.Run("grammar_c", parseChunkC)
	t.Run("grammar_go", parseChunkGo)
	t.Run("grammar_java", parseChunkJava)
	t.Run("grammar_js", parseChunkJS)
	t.Run("grammar_metal", parseChunkMetal)
	t.Run("grammar_python", parseChunkPython)
	t.Run("grammar_rust", parseChunkRust)
	t.Run("grammar_templ", parseChunkTempl)
	t.Run("grammar_ts", parseChunkTS)
}

func TestEngine_matchInnerRule(t *testing.T) {
	eng := &Engine{}
	rules := parseGrammarText("R = Name:Ident \"=\"\nR = \"var\" Name:Ident\nS = Path:String\nE = \"x\"\n")

	t.Run("no rules", func(t *testing.T) {
		lex := NewLexer("a =", nil)
		caps, ok := eng.matchInnerRule(lex, nil)
		assert.False(t, ok)
		assert.Nil(t, caps)
	})
	t.Run("first alternative matches and consumes", func(t *testing.T) {
		lex := NewLexer("a = 1", nil)
		caps, ok := eng.matchInnerRule(lex, rules["R"])
		require.True(t, ok)
		assert.Equal(t, "a", caps["Name"])
		assert.Equal(t, 2, lex.Position())
	})
	t.Run("second alternative", func(t *testing.T) {
		caps, ok := eng.matchInnerRule(NewLexer("var z", nil), rules["R"])
		require.True(t, ok)
		assert.Equal(t, "z", caps["Name"])
	})
	t.Run("no match restores position", func(t *testing.T) {
		lex := NewLexer("1 2", nil)
		_, ok := eng.matchInnerRule(lex, rules["R"])
		assert.False(t, ok)
		assert.Equal(t, 0, lex.Position())
	})
	t.Run("string capture is unquoted", func(t *testing.T) {
		caps, ok := eng.matchInnerRule(NewLexer(`"fmt"`, nil), rules["S"])
		require.True(t, ok)
		assert.Equal(t, "fmt", caps["Path"])
	})
	t.Run("match without captures does not count", func(t *testing.T) {
		lex := NewLexer("x", nil)
		_, ok := eng.matchInnerRule(lex, rules["E"])
		assert.False(t, ok)
		assert.Equal(t, 0, lex.Position())
	})
	t.Run("input ends early", func(t *testing.T) {
		_, ok := eng.matchInnerRule(NewLexer("a", nil), rules["R"])
		assert.False(t, ok)
	})
}

func TestEngine_matchRule(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)
	rules := eng.Grammars[".go"]

	t.Run("unknown rule", func(t *testing.T) {
		lex := NewLexer("func f() {}", rules)
		nodes, edges, err := eng.matchRule(lex, rules, "Nope")
		assert.ErrorContains(t, err, "rule Nope not found")
		assert.Nil(t, nodes)
		assert.Nil(t, edges)
	})
	t.Run("function matches", func(t *testing.T) {
		lex := NewLexer("func f() {\n g()\n}\n", rules)
		nodes, edges, err := eng.matchRule(lex, rules, "Function")
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		assert.Equal(t, "f", nodes[0].Name)
		assert.Equal(t, "func", nodes[0].Type)
		assert.Equal(t, "( )", nodes[0].Metadata["Signature"])
		assert.Equal(t, 3, nodes[0].EndLine)
		require.Len(t, edges, 1)
		assert.Equal(t, "g", edges[0].Target)
	})
	t.Run("mismatch resets the lexer and reports", func(t *testing.T) {
		lex := NewLexer("type T struct {\n}\n", rules)
		nodes, _, err := eng.matchRule(lex, rules, "Function")
		assert.Error(t, err)
		assert.Nil(t, nodes)
		assert.Equal(t, 0, lex.Position())
	})
	t.Run("declaration without body is rejected", func(t *testing.T) {
		lex := NewLexer("func f();\n", rules)
		_, _, err := eng.matchRule(lex, rules, "Function")
		assert.Error(t, err)
	})
	t.Run("struct is type, interface is interface", func(t *testing.T) {
		n, _, err := eng.matchRule(NewLexer("type T struct {\n}\n", rules), rules, "Struct")
		require.NoError(t, err)
		assert.Equal(t, "type", n[0].Type)
		n, _, err = eng.matchRule(NewLexer("type I interface {\n}\n", rules), rules, "Interface")
		require.NoError(t, err)
		assert.Equal(t, "interface", n[0].Type)
	})
	t.Run("method records receiver scope", func(t *testing.T) {
		n, _, err := eng.matchRule(NewLexer("func (u *User) Get() {\n}\n", rules), rules, "Method")
		require.NoError(t, err)
		assert.Equal(t, "Get", n[0].Name)
		assert.Equal(t, "User", n[0].Scope)
	})
	t.Run("kernel node type", func(t *testing.T) {
		mr := eng.Grammars[".metal"]
		n, _, err := eng.matchRule(NewLexer("kernel void k(int a) {\n}\n", mr), mr, "KernelFunction")
		require.NoError(t, err)
		assert.Equal(t, "kernel", n[0].Type)
	})
}

func TestEngine_parseBlockEdges(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)
	rules := eng.Grammars[".go"]
	// lex positioned just after the opening BLOCK_START
	start := func(src string) *Lexer {
		lex := NewLexer(src, rules)
		lex.Next()
		return lex
	}
	newParent := func(typ, name string) *model.Node {
		return &model.Node{Type: typ, Name: name, Metadata: map[string]string{}}
	}

	t.Run("collects calls and variables, skips reserved words", func(t *testing.T) {
		parent := newParent("func", "f")
		edges, nested, endLine, err := eng.parseBlockEdges(parent, start("{\n x := 1\n g()\n if (x) {}\n pkg.H()\n}\n"), rules)
		require.NoError(t, err)
		assert.Empty(t, nested)
		assert.Equal(t, 6, endLine)
		require.Len(t, parent.Children, 1)
		assert.Equal(t, "x", parent.Children[0].Name)
		var targets []string
		for _, e := range edges {
			targets = append(targets, e.Qualifier+"."+e.Target)
		}
		assert.Contains(t, targets, ".g")
		assert.Contains(t, targets, "pkg.H")
		assert.NotContains(t, targets, ".if")
	})
	t.Run("unexpected EOF", func(t *testing.T) {
		_, _, _, err := eng.parseBlockEdges(newParent("func", "f"), start("{\n g()\n"), rules)
		assert.ErrorContains(t, err, "unexpected EOF")
	})
	t.Run("sync token at column 1 aborts", func(t *testing.T) {
		lex := start("{\n g()\nfunc next() {}\n")
		_, _, _, err := eng.parseBlockEdges(newParent("func", "f"), lex, rules)
		assert.ErrorContains(t, err, "sync token")
		assert.Equal(t, "func", lex.Peek().Value, "the sync token is left for the caller")
	})
	t.Run("nested braces keep depth", func(t *testing.T) {
		edges, _, _, err := eng.parseBlockEdges(newParent("func", "f"), start("{\n if a {\n  g()\n }\n h()\n}\n"), rules)
		require.NoError(t, err)
		assert.Len(t, edges, 2)
	})
	t.Run("type collects fields and methods", func(t *testing.T) {
		parent := newParent("type", "T")
		_, nested, _, err := eng.parseBlockEdges(parent, start("{\n Name string\n func (t *T) M() {\n }\n}\n"), rules)
		require.NoError(t, err)
		require.Len(t, nested, 1)
		assert.Equal(t, "T", nested[0].Scope)
		require.Len(t, parent.Children, 1)
		assert.Equal(t, "field", parent.Children[0].Type)
		assert.Equal(t, "string", parent.Children[0].Metadata["Type"])
	})
	t.Run("a field starts a line: the tokens of a []T or *T field pair with no other field", func(t *testing.T) {
		parent := newParent("type", "T")
		_, _, _, err := eng.parseBlockEdges(parent, start("{\n in []rune\n c rune\n p *int\n n int\n}\n"), rules)
		require.NoError(t, err)
		var fields []string
		for _, c := range parent.Children {
			fields = append(fields, c.Name+" "+c.Metadata["Type"])
		}
		assert.Equal(t, []string{"c rune", "n int"}, fields)
	})
	t.Run("interface methods go to metadata", func(t *testing.T) {
		parent := newParent("interface", "I")
		_, _, _, err := eng.parseBlockEdges(parent, start("{\n A(x int)\n B()\n}\n"), rules)
		require.NoError(t, err)
		assert.Equal(t, "A,B", parent.Metadata["InterfaceMethods"])
	})
}

func TestEngine_recoverIsland(t *testing.T) {
	eng := &Engine{}

	t.Run("no recover rules consumes one token", func(t *testing.T) {
		lex := NewLexer("a b c", nil)
		eng.recoverIsland(lex, map[string][]*Rule{})
		assert.Equal(t, 1, lex.Position())
	})
	t.Run("skips to the sync point", func(t *testing.T) {
		rules := parseGrammarText("Recover = skip_until \"func\" \"type\"\n")
		lex := NewLexer("junk more func x", nil)
		eng.recoverIsland(lex, rules)
		assert.Equal(t, "func", lex.Peek().Value)
	})
	t.Run("always makes progress when starting on a sync token", func(t *testing.T) {
		rules := parseGrammarText("Recover = skip_until \"func\"\n")
		lex := NewLexer("func func", nil)
		eng.recoverIsland(lex, rules)
		assert.Equal(t, 1, lex.Position())
	})
	t.Run("runs to EOF without a sync point", func(t *testing.T) {
		rules := parseGrammarText("Recover = skip_until \"func\"\n")
		lex := NewLexer("a b c", nil)
		eng.recoverIsland(lex, rules)
		assert.Equal(t, rune(scanner.EOF), lex.Peek().Type)
	})
}

func TestReservedWords(t *testing.T) {
	t.Run("collects all steps of all rules", func(t *testing.T) {
		rules := parseGrammarText("ReservedWords = \"if\" \"for\"\nReservedWords = \"switch\"\n")
		assert.Equal(t, map[string]bool{"if": true, "for": true, "switch": true}, reservedWords(rules))
	})
	t.Run("none declared", func(t *testing.T) {
		assert.Empty(t, reservedWords(map[string][]*Rule{}))
	})
	t.Run("nil rules", func(t *testing.T) {
		assert.Empty(t, reservedWords(nil))
	})
}

func TestRuleDeclaresBodyDoc(t *testing.T) {
	tests := []struct {
		name string
		rule *Rule
		want bool
	}{
		{"body doc", &Rule{Sequence: []Step{{Target: "def"}, {Capture: "Doc", Target: "body"}}}, true},
		{"doc before", &Rule{Sequence: []Step{{Capture: "Doc", Target: "before"}}}, false},
		{"no doc step", &Rule{Sequence: []Step{{Target: "func"}}}, false},
		{"empty sequence", &Rule{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ruleDeclaresBodyDoc(tc.rule))
		})
	}
}

func TestStartsInnerVar(t *testing.T) {
	rules := parseGrammarText("InnerVar = \"const\" Name:Ident\nInnerVar = Name:Ident \":=\"\n")["InnerVar"]
	t.Run("leading literal matches", func(t *testing.T) {
		assert.True(t, startsInnerVar(rules, "const"))
	})
	t.Run("other keyword does not match", func(t *testing.T) {
		assert.False(t, startsInnerVar(rules, "function"))
	})
	t.Run("captured leading step does not match", func(t *testing.T) {
		assert.False(t, startsInnerVar(rules, "x"))
	})
	t.Run("no rules", func(t *testing.T) {
		assert.False(t, startsInnerVar(nil, "const"))
	})
}

func parseChunkC(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "single_function_with_comments",
			code: `
/* CDoc */
void my_func(int a) {
	int b = 1;
	my_call();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
void missingStart()
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_end_bracket",
			code: `
void missingEnd() {
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			code: `
void poorIndent() {
int a = 1;
helper();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "poorIndent", nodes[0].Name)
			},
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
#include <stdio.h>
#include <stdlib.h>

// doc1
void first() {
	int a = 1;
}

int global_var = 42;

/* doc2 */
void second() {
	int b = 2;
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 5, nodes[0].CommentStartLine)
				assert.Equal(t, 5, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 12, nodes[1].CommentStartLine)
				assert.Equal(t, 12, nodes[1].CommentEndLine)
				assert.Equal(t, 8, nodes[0].EndLine)
				assert.Equal(t, 15, nodes[1].EndLine)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".c")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

func parseChunkGo(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err, "Engine must initialize")

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
		checkEdges func(*testing.T, []*model.Edge)
	}{
		{
			name: "single_function_with_comments",
			code: `
// FuncDoc
func myFunc(a int) {
	var b = 1
	myCall()
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "myFunc", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
func missingStart() 
	var a = 1
func validFunc() {
	var b = 2
}
			`,
			wantNodes: 1,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "validFunc", nodes[0].Name)
			},
		},
		{
			name: "missing_end_bracket",
			code: `
func missingEnd() {
	var a = 1
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			code: `
func poorlyIndented() {
var a = 1
myCall()
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "poorlyIndented", nodes[0].Name)
				require.Len(t, nodes[0].Children, 1)
				assert.Equal(t, "a", nodes[0].Children[0].Name)
			},
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
import (
	"fmt"
	"strings"
)

// doc1
func first() {
	var a = 1
}

var globalNoise = 42
const myConst = "hello"

/* doc2 */
func second() {
	var b = 2
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 7, nodes[0].CommentStartLine)
				assert.Equal(t, 7, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 15, nodes[1].CommentStartLine)
				assert.Equal(t, 15, nodes[1].CommentEndLine)
				assert.Equal(t, 10, nodes[0].EndLine)
				assert.Equal(t, 18, nodes[1].EndLine)
			},
		},
		{
			name: "qualified_and_bare_calls",
			code: `
func handler() {
	fmt.Println("hi")
	helper()
}
			`,
			wantNodes: 1,
			wantEdges: 2,
			checkEdges: func(t *testing.T, edges []*model.Edge) {
				byTarget := make(map[string]*model.Edge, len(edges))
				for _, e := range edges {
					byTarget[e.Target] = e
				}
				require.Contains(t, byTarget, "Println")
				assert.Equal(t, "fmt", byTarget["Println"].Qualifier, "qualified call should capture its package qualifier")
				require.Contains(t, byTarget, "helper")
				assert.Equal(t, "", byTarget["helper"].Qualifier, "bare call should have no qualifier")
			},
		},
		{
			// Regression: type conversions, builtins, and
			// keyword-with-parenthesized-condition/closure-literal all
			// parse identically to "Target(" -- a real bug found by
			// generating an architecture-flow diagram for a real GPU math
			// library and seeing the vast majority of its calls come back
			// unresolvable: int32(x)/uint32(x)/... alone accounted for
			// over a thousand of them. None of these are real calls to a
			// node this graph could ever resolve, so they must never
			// become edges at all (see ReservedWords in go.grammar and
			// parseBlockEdges's InnerCall handling).
			name: "reserved_words_are_never_call_targets",
			code: `
func convert(x int) {
	a := int32(x)
	b := uint32(a)
	c := float64(b)
	n := len(fmt.Sprintf("%d", c))
	if (n > 0) {
		helper()
	}
	fn := func(y int) int { return y }
	_ = fn(n)
}
			`,
			wantNodes: 1,
			// fmt.Sprintf, helper(), and fn(n) -- calling a local closure
			// variable through its name is a genuine call (fn isn't a
			// reserved word), so it's correctly captured; int32/uint32/
			// float64/len/if/func are the ones that must NOT show up.
			wantEdges: 3,
			checkEdges: func(t *testing.T, edges []*model.Edge) {
				var targets []string
				for _, e := range edges {
					targets = append(targets, e.Target)
				}
				assert.ElementsMatch(t, []string{"Sprintf", "helper", "fn"}, targets,
					"int32/uint32/float64/len/if/func must never appear as call targets")
			},
		},
		{
			name: "interface_declares_method_signatures",
			code: `
type Writer interface {
	Write(p []byte) (n int, err error)
	Close()
}
			`,
			wantNodes: 1,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "interface", nodes[0].Type)
				assert.Equal(t, "Writer", nodes[0].Name)
				assert.Equal(t, "Write,Close", nodes[0].Metadata["InterfaceMethods"])
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".go")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
			if tc.checkEdges != nil {
				tc.checkEdges(t, edges)
			}
		})
	}
}

func parseChunkJava(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
		checkEdges func(*testing.T, []*model.Edge)
	}{
		{
			name: "single_function_with_comments",
			code: `
/* JavaDoc */
public void my_func(int a) {
	int b = 1;
	my_call();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
public void missingStart()
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_end_bracket",
			code: `
public void missingEnd() {
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			code: `
public void poorIndent() {
int a = 1;
helper();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "poorIndent", nodes[0].Name)
			},
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
import java.util.List;
import java.util.ArrayList;

// doc1
public void first() {
	int a = 1;
}

private static final int NOISE = 42;

/* doc2 */
public void second() {
	int b = 2;
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 5, nodes[0].CommentStartLine)
				assert.Equal(t, 5, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 12, nodes[1].CommentStartLine)
				assert.Equal(t, 12, nodes[1].CommentEndLine)
				assert.Equal(t, 8, nodes[0].EndLine)
				assert.Equal(t, 15, nodes[1].EndLine)
			},
		},
		{
			name: "class_method_becomes_a_real_node",
			code: `
public class Greeter {
	public void greet() {
		helper();
	}
}
			`,
			wantNodes: 2,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "type", nodes[0].Type)
				assert.Equal(t, "Greeter", nodes[0].Name)
				assert.Equal(t, "func", nodes[1].Type)
				assert.Equal(t, "greet", nodes[1].Name)
				assert.Equal(t, "Greeter", nodes[1].Scope)
			},
			checkEdges: func(t *testing.T, edges []*model.Edge) {
				assert.Equal(t, "greet", edges[0].Source)
				assert.Equal(t, "helper", edges[0].Target)
			},
		},
		{
			name: "interface_declares_method_signatures",
			code: `
interface Shape {
	double area();
	double perimeter();
}
			`,
			wantNodes: 1,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "interface", nodes[0].Type)
				assert.Equal(t, "Shape", nodes[0].Name)
				assert.Equal(t, "area,perimeter", nodes[0].Metadata["InterfaceMethods"])
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".java")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
			if tc.checkEdges != nil {
				tc.checkEdges(t, edges)
			}
		})
	}
}

func parseChunkJS(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "missing_indentation",
			code: `
function f() {
const a = 1;
helper();
}
`,
			wantNodes: 1,
			wantEdges: 1,
		},
		{
			name: "single_function_with_comments",
			code: `
/* JSDoc */
function my_func(a) {
	let b = 1;
	my_call();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "arrow_function",
			code: `
const myArrow = (a, b) => {
	let c = a + b;
}
			`,
			wantNodes: 1,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "myArrow", nodes[0].Name)
			},
		},
		{
			name: "class_with_methods",
			code: `
class MyClass {
	constructor() {
		this.a = 1;
	}
	
	async myMethod() {
		await something();
	}
}
			`,
			wantNodes: 3,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "type", nodes[0].Type)
				assert.Equal(t, "MyClass", nodes[0].Name)
				assert.Equal(t, "func", nodes[1].Type)
				assert.Equal(t, "constructor", nodes[1].Name)
				assert.Equal(t, "MyClass", nodes[1].Scope)
				assert.Equal(t, "func", nodes[2].Type)
				assert.Equal(t, "myMethod", nodes[2].Name)
				assert.Equal(t, "MyClass", nodes[2].Scope)
			},
		},
		{
			name: "single_quoted_strings",
			code: `
function greet(a) {
	let msg = 'hello world';
	let other = "double 'quoted' too";
	my_call();
}
			` + "",
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "greet", nodes[0].Name)
				require.Len(t, nodes[0].Children, 2)
				assert.Equal(t, "msg", nodes[0].Children[0].Name)
				assert.Equal(t, "other", nodes[0].Children[1].Name)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
function missingStart()
	let a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".js")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

func parseChunkMetal(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "inline_function",
			code: `
inline void blend(float a) {
	mix_it(a);
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "kernel", nodes[0].Type)
				assert.Equal(t, "blend", nodes[0].Name)
				assert.Equal(t, 4, nodes[0].EndLine)
			},
		},
		{
			name: "single_function_with_comments",
			code: `
/* BlockDoc */
kernel void my_kernel(device float *data) {
	int a = 1;
	helper_func();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "kernel", nodes[0].Type)
				assert.Equal(t, "my_kernel", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
kernel void missingStart(device float *data)
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_end_bracket",
			code: `
kernel void missingEnd(device float *data) {
	int a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			code: `
kernel void poorIndent() {
int a = 1;
helper();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "poorIndent", nodes[0].Name)
			},
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
#include <metal_stdlib>
using namespace metal;

// doc1
kernel void first() {
	int a = 1;
}

constant int noise = 42;

/* doc2 */
kernel void second() {
	int b = 2;
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 5, nodes[0].CommentStartLine)
				assert.Equal(t, 5, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 12, nodes[1].CommentStartLine)
				assert.Equal(t, 12, nodes[1].CommentEndLine)
				assert.Equal(t, 8, nodes[0].EndLine)
				assert.Equal(t, 15, nodes[1].EndLine)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".metal")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

func parseChunkPython(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "single_function_with_comments",
			code: `
# PythonDoc
def my_func(a):
	b = 1
	my_call()
`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				require.Len(t, nodes[0].Children, 1)
				assert.Equal(t, "b", nodes[0].Children[0].Name)
				assert.Equal(t, 7, nodes[0].EndLine)
			},
		},
		{
			name: "docstring_in_body",
			code: `
def my_func(a):
	"""This is the docstring.
	It spans two lines."""
	b = 1
	my_call()
` + "",
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 3, nodes[0].CommentStartLine)
				assert.Equal(t, 4, nodes[0].CommentEndLine)
				require.Len(t, nodes[0].Children, 1)
				assert.Equal(t, "b", nodes[0].Children[0].Name)
			},
		},
		{
			name: "single_quoted_and_double_quoted_strings",
			code: `
def greet(a):
	msg = 'hello world'
	other = "double 'quoted' too"
	my_call()
` + "",
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "greet", nodes[0].Name)
				require.Len(t, nodes[0].Children, 2)
				assert.Equal(t, "msg", nodes[0].Children[0].Name)
				assert.Equal(t, "other", nodes[0].Children[1].Name)
			},
		},
		{
			name: "missing_start_bracket",
			// In python our fuzzy block parsing doesn't apply directly to brackets, but if the colon
			// is missing and indentation increases, a block is still virtually created!
			code: `
def missingStart
	a = 1
`,
			wantNodes: 1,
			wantEdges: 0,
		},
		{
			name: "missing_end_bracket",
			// It is mathematically impossible to have a missing end bracket in Python now
			// because the preprocessor perfectly flushes the stack at EOF.
			// We simulate it by having a file abruptly end while indented.
			code: `
def missingEnd():
	a = 1
`,
			wantNodes: 1, // It perfectly flushes the block and parses!
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			// If a Python user forgets to indent, the preprocessor will never inject a '{'.
			// The fuzzy parser will scan until EOF looking for a block and eventually discard it.
			code: `
def poorIndent():
a = 1
helper()
`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
import os
import sys

# doc1
def first():
	a = 1

NOISE = 42

# doc2
def second():
	b = 2
`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 5, nodes[0].CommentStartLine)
				assert.Equal(t, 5, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 12, nodes[1].CommentStartLine)
				assert.Equal(t, 12, nodes[1].CommentEndLine)
				assert.Equal(t, 9, nodes[0].EndLine)
				assert.Equal(t, 16, nodes[1].EndLine)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".py")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

func parseChunkRust(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "single_function_with_comments",
			code: `
/* RustDoc */
fn my_func(a: i32) {
	let b = 1;
	my_call();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "my_func", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 6, nodes[0].EndLine)
			},
		},
		{
			name: "missing_start_bracket",
			code: `
fn missingStart()
	let a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_end_bracket",
			code: `
fn missingEnd() {
	let a = 1;
			`,
			wantNodes: 0,
			wantEdges: 0,
		},
		{
			name: "missing_indentation",
			code: `
fn poorIndent() {
let a = 1;
helper();
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "poorIndent", nodes[0].Name)
			},
		},
		{
			name: "multiple_functions_with_imports_and_noise",
			code: `
use std::collections::HashMap;

// doc1
fn first() {
	let a = 1;
}

const NOISE: i32 = 42;

/* doc2 */
fn second() {
	let b = 2;
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "first", nodes[0].Name)
				assert.Equal(t, 4, nodes[0].CommentStartLine)
				assert.Equal(t, 4, nodes[0].CommentEndLine)
				assert.Equal(t, "second", nodes[1].Name)
				assert.Equal(t, 11, nodes[1].CommentStartLine)
				assert.Equal(t, 11, nodes[1].CommentEndLine)
				assert.Equal(t, 7, nodes[0].EndLine)
				assert.Equal(t, 14, nodes[1].EndLine)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".rs")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

const templSource = `package views

import (
	"fmt"

	"coder/ui"
)

// Card shows one thing.
templ Card(title string) {
	<div class="card">
		<h2>{ title }</h2>
		<p>It's not Go text, and { "{" } is a string.</p>
		@ui.Badge(title) {
			{ fmt.Sprintf("%d", 1) }
		}
		@helper()
		if title != "" {
			<span>shown</span>
		}
	</div>
}

templ (p Page) Body() {
	<main>{ children... }</main>
}

css bar() {
	color: red;
}

script hello(name string) {
	console.log(name);
}

func helper() string { return "x" }

type Props struct {
	Name string
}
`

func parseChunkTempl(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	nodes, edges, err := eng.ParseChunk(templSource, ".templ")
	require.NoError(t, err)

	byName := map[string]*model.Node{}
	for _, n := range nodes {
		byName[n.Name] = n
	}
	for _, name := range []string{"Card", "Body", "bar", "hello", "helper", "Props"} {
		assert.Contains(t, byName, name, "node %s must be indexed", name)
	}

	card := byName["Card"]
	require.NotNil(t, card)
	assert.Equal(t, "func", card.Type)
	assert.Equal(t, 10, card.Line)
	assert.Equal(t, 22, card.EndLine, "a component ends at its closing brace, past HTML and { } expressions")
	assert.Equal(t, 9, card.CommentStartLine, "the comment above a templ declaration documents it")

	assert.Equal(t, 24, byName["Body"].Line)
	assert.Equal(t, 26, byName["Body"].EndLine)
	assert.Equal(t, 28, byName["bar"].Line)
	assert.Equal(t, 32, byName["hello"].Line)
	assert.Equal(t, "func", byName["helper"].Type)
	assert.Equal(t, "type", byName["Props"].Type)

	var calls []string
	for _, e := range edges {
		if e.Source == "Card" {
			q := ""
			if e.Qualifier != "" {
				q = e.Qualifier + "."
			}
			calls = append(calls, q+e.Target)
		}
	}
	assert.Contains(t, calls, "ui.Badge", "@pkg.Component(...) is a call")
	assert.Contains(t, calls, "helper", "@Component(...) is a call")
}

func parseChunkTS(t *testing.T) {
	eng, err := NewEngine(nil)
	require.NoError(t, err)

	tests := []struct {
		name       string
		code       string
		wantNodes  int
		wantEdges  int
		checkNodes func(*testing.T, []*model.Node)
	}{
		{
			name: "missing_indentation",
			code: `
function f() {
let a = 1;
helper();
}
`,
			wantNodes: 1,
			wantEdges: 1,
		},
		{
			name: "function_with_types",
			code: `
// TSDoc
function myFunc(a: string): number {
	const b = 1;
	myCall();
	return b;
}
			`,
			wantNodes: 1,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "func", nodes[0].Type)
				assert.Equal(t, "myFunc", nodes[0].Name)
				assert.Equal(t, 2, nodes[0].CommentStartLine)
				assert.Equal(t, 2, nodes[0].CommentEndLine)
				assert.Equal(t, 7, nodes[0].EndLine)
			},
		},
		{
			name: "interface_and_type",
			code: `
interface MyInterface {
	greet(name: string): void;
	prop: string;
}

type MyType = {
	prop: number;
}
			`,
			wantNodes: 2,
			wantEdges: 0,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "interface", nodes[0].Type)
				assert.Equal(t, "MyInterface", nodes[0].Name)
				assert.Equal(t, "greet", nodes[0].Metadata["InterfaceMethods"])
				assert.Equal(t, "type", nodes[1].Type)
				assert.Equal(t, "MyType", nodes[1].Name)
			},
		},
		{
			name: "class_method_becomes_a_real_node",
			code: `
class Greeter {
	greet(): void {
		helper();
	}
}
			`,
			wantNodes: 2,
			wantEdges: 1,
			checkNodes: func(t *testing.T, nodes []*model.Node) {
				assert.Equal(t, "type", nodes[0].Type)
				assert.Equal(t, "Greeter", nodes[0].Name)
				assert.Equal(t, "func", nodes[1].Type)
				assert.Equal(t, "greet", nodes[1].Name)
				assert.Equal(t, "Greeter", nodes[1].Scope)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges, err := eng.ParseChunk(tc.code, ".ts")
			require.NoError(t, err)
			require.Len(t, nodes, tc.wantNodes, "Expected %d nodes, got %d", tc.wantNodes, len(nodes))
			require.Len(t, edges, tc.wantEdges, "Expected %d edges, got %d", tc.wantEdges, len(edges))
			if tc.checkNodes != nil {
				tc.checkNodes(t, nodes)
			}
		})
	}
}

func FuzzEngine_ParseChunk(f *testing.F) {
	eng, err := NewEngine(nil)
	require.NoError(f, err)
	seeds := map[string]string{
		".go":     "package p\n\n// Doc\nfunc (u *User) GetName() {\n\tx := 1\n\tpkg.H(x)\n}\n\ntype T struct {\n\tName string\n}\n",
		".py":     "class A:\n    def f(self):\n        \"\"\"doc\"\"\"\n        g()\n",
		".c":      "/* CDoc */\nvoid my_func(int a) {\n  helper(a);\n}\n",
		".js":     "function f() {\n  const a = 1;\n  g(a);\n}\n",
		".ts":     "function myFunc(a: string): number {\n  return g(a);\n}\n",
		".java":   "class A {\n  void f() { g(); }\n}\n",
		".rs":     "fn main() {\n    helper();\n}\n",
		".metal":  "kernel void k(device float* a) {\n  a[0] = f(1);\n}\ninline void h() {\n}\n",
		".templ":  templSource,
		".broken": "func missingEnd() {\n\tx := 1\n",
	}
	for ext, src := range seeds {
		f.Add(src, ext)
		f.Add(src, ".go")
	}
	f.Fuzz(func(t *testing.T, src, ext string) {
		nodes, edges, err := eng.ParseChunk(src, ext)
		if err != nil {
			return
		}
		// Preprocess adds at most one brace per line, and every node, child
		// and edge is made from at least one token of that text.
		bound := 2*len(src) + 2*(strings.Count(src, "\n")+1)
		require.LessOrEqual(t, len(nodes)+len(edges), bound)
		for _, n := range nodes {
			require.LessOrEqual(t, len(n.Children), bound)
			require.LessOrEqual(t, n.Line, n.EndLine+1)
		}
		eng.TakeProblems()
	})
}
