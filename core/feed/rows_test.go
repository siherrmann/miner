package feed_test

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

const rowsDoc = "# Mietrecht\n\nDer Vermieter muss die Wohnung in einem Zustand uebergeben, der zum vertragsgemaessen Gebrauch geeignet ist, und sie waehrend der Mietzeit in diesem Zustand erhalten. Er traegt die Lasten der Wohnung und die Kosten der Reparaturen.\n\n## Pflichten des Mieters\n\nDer Mieter zahlt die vereinbarte Miete puenktlich zu Beginn jedes Monats und behandelt die Wohnung pfleglich. Schaeden zeigt er dem Vermieter unverzueglich an, damit dieser sie beheben kann.\n"

// rowsCode is a Go file with one function long enough to be cut into several chunks and one short function.
func rowsCode() string {
	var b strings.Builder
	b.WriteString("package calc\n\n// Total weighs every slot of the order and adds the weighted amounts up.\nfunc Total(xs []int) int {\n\tt := 0\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "\tt += xs[%d] * weightOfSlot(%d, len(xs))\n", i, i)
	}
	b.WriteString("\treturn t\n}\n\n// Half halves the amount of an order for the discount.\nfunc Half(n int) int { return n / 2 }\n")
	return b.String()
}

// rowsWorkspace holds the folder proj with rowsDoc as proj/docs/doc.md and rowsCode as proj/src/calc.go (pipeline code), indexed at the structure level.
func rowsWorkspace(t testing.TB) *knowledge.Workspace {
	t.Helper()
	return rowsWorkspaceOn(t, newStore(t), t.TempDir())
}

// rowsWorkspaceOn is rowsWorkspace on the store st with the cache folder cache.
func rowsWorkspaceOn(t testing.TB, st store.Store, cache string) *knowledge.Workspace {
	t.Helper()
	ws := openOn(t, st, cache)
	require.NoError(t, ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	require.NoError(t, ws.UpdateAttrs(ctx, "proj/src", knowledge.Attrs{Pipeline: catalog.PipelineCode}))
	_, err := ws.Put(ctx, "proj/docs/doc.md", []byte(rowsDoc), "")
	require.NoError(t, err)
	_, err = ws.Put(ctx, "proj/src/calc.go", []byte(rowsCode()), "")
	require.NoError(t, err)
	require.NoError(t, ws.UpdateAttrs(ctx, "proj", knowledge.Attrs{Level: catalog.LevelStruct}))
	build(t, ws)
	return ws
}

// putFile adds a file to the workspace and indexes it.
func putFile(t testing.TB, ws *knowledge.Workspace, p, text string) {
	t.Helper()
	_, err := ws.Put(ctx, p, []byte(text), "")
	require.NoError(t, err)
	build(t, ws)
}

// syntheticRows gives atom i of atoms i+1 rows of width d with distinct values.
func syntheticRows(atoms []model.RowAtom, d int) []feed.AtomRows {
	out := make([]feed.AtomRows, len(atoms))
	for i, a := range atoms {
		it := feed.AtomRows{Atom: a}
		for r := 0; r <= i; r++ {
			it.Tokens = append(it.Tokens, int32(1000*i+r))
			for c := 0; c < d; c++ {
				it.Rows = append(it.Rows, float32(i)+float32(r)/10+float32(c)/100)
			}
		}
		out[i] = it
	}
	return out
}

// float32s decodes little endian float32 values.
func float32s(b []byte) []float32 {
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out
}

const headingsDoc = "Ein Vorwort ohne Ueberschrift, das vor jedem Titel steht und deshalb ohne Kopf gelesen wird, so lang wie ein Absatz eben ist, damit es ein eigenes Atom bleibt.\n\n" +
	"### Nebenkosten  \n\nDie Nebenkosten traegt der Mieter, soweit der Vertrag es bestimmt, und der Vermieter rechnet sie einmal im Jahr ab, spaetestens zwoelf Monate nach dem Ende des Zeitraums.\n" +
	"#hashtag am Zeilenanfang ist keine Ueberschrift, sondern gehoert zum Absatz davor und wird mit ihm gelesen.\n\n" +
	"Die Abrechnung muss nachvollziehbar sein und die Kosten nach dem vereinbarten Schluessel verteilen, sonst kann der Mieter ihr widersprechen und die Zahlung verweigern, bis der Vermieter die Belege vorlegt und jede Position so erklaert, dass ein Laie sie ohne Hilfe pruefen kann.\n"

func TestUnder(t *testing.T) {
	ws := rowsWorkspace(t)
	for _, tc := range []struct {
		name string
		skip []string
		want int
	}{
		{"nothing skipped", nil, 7},
		{"a folder with a trailing slash", []string{"proj/docs/"}, 5},
		{"a folder with a leading slash, empty entries ignored", []string{"", "/proj/src"}, 2},
		{"only whole path components", []string{"proj/do", "proj/src/calc"}, 7},
		{"a file is its own folder", []string{"proj/src/calc.go"}, 2},
		{"the parent of everything", []string{"proj"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, SkipPrefix: tc.skip})
			require.NoError(t, err)
			assert.Len(t, got, tc.want)
		})
	}
}

func TestSkipped(t *testing.T) {
	ws := rowsWorkspace(t)
	for _, tc := range []struct {
		name string
		skip []string
		want int
	}{
		{"nothing skipped", nil, 7},
		{"one extension", []string{".md"}, 5},
		{"in any case", []string{".GO"}, 2},
		{"several extensions", []string{".css", ".go", ".md"}, 0},
		{"an extension without the dot matches nothing", []string{"md"}, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, SkipExt: tc.skip})
			require.NoError(t, err)
			assert.Len(t, got, tc.want)
		})
	}
}

func TestRowKey(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	require.NotEmpty(t, all)
	a := all[0]
	require.NotEmpty(t, a.Head)

	t.Run("the same hash under another head has rows of its own", func(t *testing.T) {
		other := a
		other.Head = "## Anderswo"
		_, err := feed.CreateRow(ctx, ws, "sig", syntheticRows([]model.RowAtom{other}, 2))
		require.NoError(t, err)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		assert.Contains(t, pend, a)
	})
	t.Run("the same hash and head are the same rows wherever the atom is", func(t *testing.T) {
		moved := a
		moved.Path, moved.Line, moved.Text = "elsewhere.md", 99, "anything"
		_, err := feed.CreateRow(ctx, ws, "sig", syntheticRows([]model.RowAtom{moved}, 2))
		require.NoError(t, err)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		assert.NotContains(t, pend, a)
		assert.Len(t, pend, len(all)-1)
	})
}

func TestScopeAtoms(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	require.Len(t, all, 7)

	t.Run("documents in path order, atoms in file order, with line and heading", func(t *testing.T) {
		var paths []string
		for _, a := range all {
			paths = append(paths, a.Path)
		}
		assert.Equal(t, []string{"proj/docs/doc.md", "proj/docs/doc.md", "proj/src/calc.go", "proj/src/calc.go", "proj/src/calc.go", "proj/src/calc.go", "proj/src/calc.go"}, paths)
		assert.Equal(t, 3, all[0].Line)
		assert.Equal(t, "Mietrecht", all[0].Heading)
		assert.Equal(t, 7, all[1].Line)
		assert.Equal(t, "Pflichten des Mieters", all[1].Heading)
		code := rowsCode()
		prev := 0
		for _, a := range all[2:] {
			i := strings.Index(code, a.Text)
			require.GreaterOrEqual(t, i, prev, "the chunks tile the file in order")
			assert.Equal(t, 1+strings.Count(code[:i], "\n"), a.Line)
			prev = i
		}
	})
	t.Run("the prefix limits the scope to whole path components", func(t *testing.T) {
		for prefix, want := range map[string]int{"proj": 7, "/proj/docs/": 2, "proj/src": 5, "proj/src/calc.go": 5, "proj/do": 0, "other": 0} {
			got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: prefix})
			require.NoError(t, err)
			assert.Len(t, got, want, prefix)
		}
	})
	t.Run("test files are left out on request", func(t *testing.T) {
		ws := rowsWorkspace(t)
		putFile(t, ws, "proj/src/calc_test.go", "package calc\n\nfunc TestHalf(t *testing.T) {}\n")
		with, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/src"})
		require.NoError(t, err)
		without, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/src", NoTests: true})
		require.NoError(t, err)
		assert.Greater(t, len(with), len(without))
		for _, a := range without {
			assert.False(t, a.Test, a.Path)
		}
	})
	t.Run("lists the atoms whether they have rows or not", func(t *testing.T) {
		ws := rowsWorkspace(t)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		_, err = feed.CreateRow(ctx, ws, "sig", syntheticRows(pend[:3], 2))
		require.NoError(t, err)
		got, err := feed.ListRow(ctx, ws, model.RowFilter{})
		require.NoError(t, err)
		assert.Equal(t, all, got)
	})
	t.Run("a copy of a file is read once", func(t *testing.T) {
		putFile(t, ws, "proj/docs/copy.md", rowsDoc)
		got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		require.Len(t, got, len(all))
		for i := range all {
			assert.Equal(t, all[i].Hash, got[i].Hash)
			// the blob is read under its first path (copy.md sorts before doc.md), which the head names
			assert.Equal(t, strings.Replace(all[i].Head, "proj/docs/doc.md", "proj/docs/copy.md", 1), got[i].Head)
		}
	})
}

func TestCodeHead(t *testing.T) {
	ws := rowsWorkspace(t)
	code, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/src"})
	require.NoError(t, err)
	require.Len(t, code, 5)

	t.Run("a chunk before any declaration has the path", func(t *testing.T) {
		assert.Equal(t, "// proj/src/calc.go", code[0].Head)
		assert.Contains(t, code[0].Text, "package calc")
	})
	t.Run("a chunk inside a declaration has the path and its first code line", func(t *testing.T) {
		for _, a := range code[1:4] {
			assert.Equal(t, "// proj/src/calc.go\nfunc Total(xs []int) int {", a.Head, a.Text)
		}
	})
	t.Run("a chunk that starts with a declaration has the path", func(t *testing.T) {
		assert.Equal(t, "// proj/src/calc.go", code[4].Head)
		assert.Contains(t, code[4].Text, "func Half")
	})
	t.Run("the model reads the head before the chunk", func(t *testing.T) {
		assert.Equal(t, code[1].Head+"\n"+code[1].Text, code[1].Read())
	})
}

func TestDocHead(t *testing.T) {
	ws := rowsWorkspace(t)

	t.Run("the path, then the nearest heading line as written", func(t *testing.T) {
		docs, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/docs"})
		require.NoError(t, err)
		require.Len(t, docs, 2)
		assert.Equal(t, "// proj/docs/doc.md\n# Mietrecht", docs[0].Head)
		assert.Equal(t, "// proj/docs/doc.md\n## Pflichten des Mieters", docs[1].Head)
	})
	t.Run("only the path before the first heading", func(t *testing.T) {
		putFile(t, ws, "proj/notes/headings.md", headingsDoc)
		got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/notes"})
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, "// proj/notes/headings.md", got[0].Head)
		assert.Equal(t, "// proj/notes/headings.md\n"+got[0].Text, got[0].Read())
	})
}

func TestHeadingLine(t *testing.T) {
	ws := rowsWorkspace(t)
	putFile(t, ws, "proj/notes/headings.md", headingsDoc)
	got, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true, Prefix: "proj/notes"})
	require.NoError(t, err)
	require.Len(t, got, 3)

	t.Run("the heading line as written, trailing blanks dropped", func(t *testing.T) {
		assert.Equal(t, "// proj/notes/headings.md\n### Nebenkosten", got[1].Head)
	})
	t.Run("a hashtag at a line start is no heading", func(t *testing.T) {
		assert.Contains(t, got[1].Text, "#hashtag")
		assert.Equal(t, "// proj/notes/headings.md\n### Nebenkosten", got[2].Head)
	})
}

func TestListRow(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	require.Len(t, all, 7)

	t.Run("only the atoms without rows are pending", func(t *testing.T) {
		_, err := feed.CreateRow(ctx, ws, "sig", syntheticRows(all[:3], 2))
		require.NoError(t, err)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		assert.Equal(t, all[3:], pend)
	})
	t.Run("none after every atom has rows", func(t *testing.T) {
		_, err := feed.CreateRow(ctx, ws, "sig", syntheticRows(all, 2))
		require.NoError(t, err)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		assert.Empty(t, pend)
	})
	t.Run("another signature still needs all", func(t *testing.T) {
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig2", Pending: true})
		require.NoError(t, err)
		assert.Equal(t, all, pend)
	})
}

func TestCreateRow(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	require.Len(t, all, 7)

	t.Run("returns how many were stored", func(t *testing.T) {
		n, err := feed.CreateRow(ctx, ws, "sig", syntheticRows(all[:2], 3))
		require.NoError(t, err)
		assert.Equal(t, 2, n)
	})
	t.Run("nothing to store", func(t *testing.T) {
		n, err := feed.CreateRow(ctx, ws, "sig", nil)
		require.NoError(t, err)
		assert.Zero(t, n)
	})
	t.Run("another width stops at the first refused atom", func(t *testing.T) {
		items := append(syntheticRows(all[2:3], 3), syntheticRows(all[3:4], 4)...)
		n, err := feed.CreateRow(ctx, ws, "sig", items)
		assert.ErrorContains(t, err, all[3].Hash)
		assert.Equal(t, 1, n)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		assert.Equal(t, all[3:], pend)
	})
	t.Run("rows without tokens are refused", func(t *testing.T) {
		_, err := feed.CreateRow(ctx, ws, "sig", []feed.AtomRows{{Atom: all[4], Rows: []float32{1, 2, 3}}})
		assert.Error(t, err)
	})
	t.Run("one store per signature", func(t *testing.T) {
		other, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "other", Pending: true})
		require.NoError(t, err)
		assert.Len(t, other, len(all), "another signature has no rows yet")
	})
	t.Run("the rows live in the store", func(t *testing.T) {
		st := newStore(t)
		ws := rowsWorkspaceOn(t, st, t.TempDir())
		all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		_, err = feed.CreateRow(ctx, ws, "sig", syntheticRows(all, 2))
		require.NoError(t, err)
		for _, f := range rowstore.Files("sig") {
			_, err := st.Stat(ctx, ".miner/knowledge/rows/"+f)
			assert.NoError(t, err, f)
		}
	})
}

func TestRowView_CopyRange(t *testing.T) {
	t.Run("the view has N rows of D float32", func(t *testing.T) {
		v, _ := openSyntheticRows(t, 3)
		assert.Equal(t, 3, v.D)
		assert.Equal(t, 1+2+3+4+5+6+7, v.N)
	})

	v, items := openSyntheticRows(t, 2)
	all := v.N * v.D * 4
	t.Run("the whole range is all rows in atom order", func(t *testing.T) {
		dst := make([]byte, all)
		assert.Equal(t, all, v.CopyRange(0, v.N, dst))
		var want []float32
		for _, it := range items {
			want = append(want, it.Rows...)
		}
		assert.Equal(t, want, float32s(dst))
	})
	t.Run("a larger buffer keeps its tail", func(t *testing.T) {
		dst := make([]byte, all+4)
		dst[len(dst)-1] = 7
		assert.Equal(t, all, v.CopyRange(0, v.N, dst))
		assert.Equal(t, byte(7), dst[len(dst)-1])
	})
	t.Run("chunks give the rows of the whole range", func(t *testing.T) {
		whole := make([]byte, all)
		v.CopyRange(0, v.N, whole)
		var got []byte
		for lo := 0; lo < v.N; lo += 3 {
			dst := make([]byte, 3*v.D*4)
			got = append(got, dst[:v.CopyRange(lo, lo+3, dst)]...)
		}
		assert.Equal(t, whole, got)
	})
}

func TestRowView_Close(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	_, err = feed.CreateRow(ctx, ws, "sig", syntheticRows(all, 2))
	require.NoError(t, err)

	t.Run("releases the mapping, twice is harmless", func(t *testing.T) {
		v, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
		require.NoError(t, err)
		assert.NoError(t, v.Close())
		assert.NoError(t, v.Close())
	})
	t.Run("the store takes rows after a view is closed", func(t *testing.T) {
		v, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
		require.NoError(t, err)
		require.NoError(t, v.Close())
		extra := all[0]
		extra.Head = "## Neu"
		n, err := feed.CreateRow(ctx, ws, "sig", syntheticRows([]model.RowAtom{extra}, 2))
		require.NoError(t, err)
		assert.Equal(t, 1, n)
	})
}

func TestMissingRowsError_Error(t *testing.T) {
	t.Run("names how many are missing and what to call", func(t *testing.T) {
		err := &feed.MissingRowsError{Missing: 2, Total: 7}
		assert.Equal(t, "feed: 2 of 7 atoms have no rows under this signature (ListRow with Pending, CreateRow)", err.Error())
	})
}

func TestOpenRow(t *testing.T) {
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	require.Len(t, all, 7)
	items := syntheticRows(all, 2)

	t.Run("an error while rows are missing", func(t *testing.T) {
		_, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
		assert.ErrorContains(t, err, "7 of 7")
		_, err = feed.CreateRow(ctx, ws, "sig", items[:5])
		require.NoError(t, err)
		_, err = feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
		assert.ErrorContains(t, err, "2 of 7")
		var missing *feed.MissingRowsError
		require.ErrorAs(t, err, &missing)
		assert.Equal(t, feed.MissingRowsError{Missing: 2, Total: 7}, *missing)
	})
	t.Run("an empty scope is an error", func(t *testing.T) {
		_, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{Prefix: "other"})
		assert.ErrorIs(t, err, feed.ErrNoAtoms)
	})
	t.Run("rows in atom order as they were put", func(t *testing.T) {
		_, err := feed.CreateRow(ctx, ws, "sig", items[5:])
		require.NoError(t, err)
		v, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
		require.NoError(t, err)
		defer v.Close()
		assert.Equal(t, all, v.Atoms)
		require.Len(t, v.Offs, len(all)+1)
		assert.Equal(t, 2, v.D)
		dst := make([]byte, v.N*v.D*4)
		v.CopyRange(0, v.N, dst)
		rows := float32s(dst)
		for i, it := range items {
			assert.Equal(t, it.Tokens, v.Tokens[v.Offs[i]:v.Offs[i+1]], "tokens of atom %d", i)
			assert.Equal(t, it.Rows, rows[v.Offs[i]*v.D:v.Offs[i+1]*v.D], "rows of atom %d", i)
		}
	})
	t.Run("a prefix maps only its atoms", func(t *testing.T) {
		v, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{Prefix: "proj/docs"})
		require.NoError(t, err)
		defer v.Close()
		assert.Equal(t, all[:2], v.Atoms)
		assert.Equal(t, append(append([]int32{}, items[0].Tokens...), items[1].Tokens...), v.Tokens)
	})
	t.Run("a workspace on another cache maps the rows the first one put", func(t *testing.T) {
		st := newStore(t)
		a, err := knowledge.Open(ctx, st, ".miner/knowledge", t.TempDir())
		require.NoError(t, err)
		require.NoError(t, a.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
		_, err = a.Put(ctx, "proj/docs/doc.md", []byte(rowsDoc), "")
		require.NoError(t, err)
		build(t, a)
		all, err := feed.ListRow(ctx, a, model.RowFilter{Sig: "sig", Pending: true})
		require.NoError(t, err)
		items := syntheticRows(all, 2)
		_, err = feed.CreateRow(ctx, a, "sig", items)
		require.NoError(t, err)
		require.NoError(t, a.Close(ctx))

		b := openOn(t, st, t.TempDir())
		v, err := feed.OpenRow(ctx, b, "sig", model.RowFilter{})
		require.NoError(t, err)
		defer v.Close()
		dst := make([]byte, v.N*v.D*4)
		assert.Equal(t, len(dst), v.CopyRange(0, v.N, dst))
		assert.Equal(t, items[0].Rows, float32s(dst)[:len(items[0].Rows)])
	})
}

// openSyntheticRows stores syntheticRows of width d for every atom of rowsWorkspace and opens them.
func openSyntheticRows(t testing.TB, d int) (*feed.RowView, []feed.AtomRows) {
	t.Helper()
	ws := rowsWorkspace(t)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(t, err)
	items := syntheticRows(all, d)
	_, err = feed.CreateRow(ctx, ws, "sig", items)
	require.NoError(t, err)
	v, err := feed.OpenRow(ctx, ws, "sig", model.RowFilter{})
	require.NoError(t, err)
	t.Cleanup(func() { v.Close() })
	return v, items
}

// FuzzPutRows checks that rows a model hands in are stored or refused, without a panic, and stored rows are no longer pending.
func FuzzCreateRow(f *testing.F) {
	ws := rowsWorkspace(f)
	all, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "sig", Pending: true})
	require.NoError(f, err)
	a := all[0]
	f.Add(2, []byte{1, 0, 0, 0, 2, 0, 0, 0}, []byte{0, 0, 128, 63, 0, 0, 0, 64, 0, 0, 64, 64, 0, 0, 128, 64})
	f.Add(0, []byte{}, []byte{})
	f.Add(3, []byte{1, 0, 0, 0}, []byte{0, 0, 128, 63})
	f.Fuzz(func(t *testing.T, ntok int, tokBytes, rowBytes []byte) {
		it := feed.AtomRows{Atom: a}
		for i := 0; i+4 <= len(tokBytes) && i < 4*min(max(ntok, 0), 64); i += 4 {
			it.Tokens = append(it.Tokens, int32(binary.LittleEndian.Uint32(tokBytes[i:])))
		}
		it.Rows = float32s(rowBytes[:min(len(rowBytes), 4096)])
		n, err := feed.CreateRow(ctx, ws, "fuzz", []feed.AtomRows{it})
		if err != nil {
			assert.Zero(t, n)
			return
		}
		require.Equal(t, 1, n)
		pend, err := feed.ListRow(ctx, ws, model.RowFilter{Sig: "fuzz", Pending: true})
		require.NoError(t, err)
		assert.NotContains(t, pend, a)
	})
}
