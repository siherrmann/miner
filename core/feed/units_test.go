package feed_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

func TestListUnit(t *testing.T) {
	ws := rowsWorkspace(t)
	atoms, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	var code, doc []model.Atom
	for _, a := range atoms {
		switch a.Path {
		case "proj/src/calc.go":
			code = append(code, a.Atom)
		case "proj/docs/doc.md":
			doc = append(doc, a.Atom)
		}
	}
	require.Greater(t, len(code), 2, "Total is cut into several chunks")
	require.NotEmpty(t, doc)
	total := rowsCode()[strings.Index(rowsCode(), "// Total") : strings.Index(rowsCode(), "\n}\n")+2]

	t.Run("the chunks of one function are shown as the whole function, once", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[:2], 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.Equal(t, total, us[0].Text)
		assert.Equal(t, 3, us[0].Line)
		assert.Equal(t, []int{0, 1}, us[0].Atoms)
		assert.False(t, us[0].Cut)
	})

	t.Run("a paragraph of a document is shown as it is", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", doc[:1], 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.Equal(t, strings.TrimRight(doc[0].Text, "\r\n"), us[0].Text)
		assert.Equal(t, doc[0].Line, us[0].Line)
	})

	t.Run("the order of the first atom of each unit is kept", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", []model.Atom{doc[0], code[1], code[0]}, 0)
		require.NoError(t, err)
		require.Len(t, us, 2)
		assert.Equal(t, "proj/docs/doc.md", us[0].Path)
		assert.Equal(t, []int{1, 2}, us[1].Atoms)
	})

	t.Run("a long declaration is cut to a window of whole lines around the atom", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[1:2], 400)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.True(t, us[0].Cut)
		assert.LessOrEqual(t, len(us[0].Text), 400)
		assert.Contains(t, us[0].Text, strings.TrimSpace(strings.SplitN(code[1].Text, "\n", 2)[0]))
		assert.Contains(t, total, us[0].Text)
		assert.Equal(t, strings.Count(rowsCode()[:strings.Index(rowsCode(), us[0].Text)], "\n")+1, us[0].Line)
	})

	t.Run("an atom the catalog does not hold is given back as it is", func(t *testing.T) {
		gone := model.Atom{Hash: "nope", Path: "proj/src/gone.go", Line: 7, Text: "func Gone() {}"}
		us, err := feed.ListUnit(ctx, ws, "", []model.Atom{gone}, 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.Equal(t, model.Unit{Path: gone.Path, Line: 7, Text: gone.Text, Atoms: []int{0}}, us[0])
	})
}

// unitAtoms are the pending atoms of rowsWorkspace, split into those of the source file and those of the document.
func unitAtoms(t testing.TB) (ws *knowledge.Workspace, code, doc []model.Atom) {
	t.Helper()
	ws = rowsWorkspace(t)
	atoms, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	for _, a := range atoms {
		switch a.Path {
		case "proj/src/calc.go":
			code = append(code, a.Atom)
		case "proj/docs/doc.md":
			doc = append(doc, a.Atom)
		}
	}
	return ws, code, doc
}

func TestEnclosing(t *testing.T) {
	ws, code, doc := unitAtoms(t)

	t.Run("a chunk inside a declaration is shown as the declaration with its comment", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[2:3], 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.True(t, strings.HasPrefix(us[0].Text, "// Total"))
		assert.True(t, strings.HasSuffix(us[0].Text, "\treturn t\n}"))
	})
	t.Run("a chunk at a declaration is shown as that declaration", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[4:5], 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.Contains(t, us[0].Text, "func Half")
		assert.NotContains(t, us[0].Text, "func Total")
	})
	t.Run("an atom outside every declaration is the atom", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", doc[1:2], 0)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.Equal(t, strings.TrimRight(doc[1].Text, "\r\n"), us[0].Text)
	})
}

func TestWindow(t *testing.T) {
	ws, code, _ := unitAtoms(t)

	for _, limit := range []int{60, 120, 400} {
		t.Run(fmt.Sprintf("a window of at most %d bytes of whole lines", limit), func(t *testing.T) {
			us, err := feed.ListUnit(ctx, ws, "", code[2:3], limit)
			require.NoError(t, err)
			require.Len(t, us, 1)
			assert.True(t, us[0].Cut)
			assert.LessOrEqual(t, len(us[0].Text), limit)
			assert.Contains(t, rowsCode(), us[0].Text+"\n", "the window ends at a line end")
		})
	}
	t.Run("a limit below one line still shows the first line of the atom", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[2:3], 1)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.NotEmpty(t, us[0].Text)
		assert.NotContains(t, us[0].Text, "\n")
	})
}

func TestLineStartOf(t *testing.T) {
	ws, code, _ := unitAtoms(t)

	t.Run("a cut window starts at a line start", func(t *testing.T) {
		us, err := feed.ListUnit(ctx, ws, "", code[2:3], 200)
		require.NoError(t, err)
		require.Len(t, us, 1)
		i := strings.Index(rowsCode(), us[0].Text)
		require.Positive(t, i)
		assert.Equal(t, byte('\n'), rowsCode()[i-1])
	})
}

// FuzzUnits checks that atoms a caller hands in, of any path, hash and text, turn into units of bounded size without a panic.
func FuzzListUnit(f *testing.F) {
	ws, code, doc := unitAtoms(f)
	for _, a := range append(code, doc...) {
		f.Add(a.Path, a.Hash, a.Text, 0)
		f.Add(a.Path, a.Hash, a.Text, 7)
	}
	f.Add("proj/src/gone.go", "nope", "func Gone() {}", 3)
	f.Fuzz(func(t *testing.T, path, hash, text string, maxChars int) {
		us, err := feed.ListUnit(ctx, ws, "", []model.Atom{{Path: path, Hash: hash, Text: text}}, maxChars)
		require.NoError(t, err)
		require.Len(t, us, 1)
		assert.LessOrEqual(t, len(us[0].Text), max(len(text), len(rowsCode()), len(rowsDoc)))
	})
}
