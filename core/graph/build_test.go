package graph

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/feed/feedtest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/parser"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var ctx = context.Background()

// fakeModel is a deterministic stand-in for the real model: every word that
// starts with a capital letter and has at least 5 letters is an entity.
type fakeModel struct{ calls, texts int }

func (m *fakeModel) Sig() string { return "fake-v1" }

func (m *fakeModel) Extract(_ context.Context, texts []string) ([][]ents.Span, error) {
	m.calls++
	m.texts += len(texts)
	out := make([][]ents.Span, len(texts))
	for i, t := range texts {
		start := -1
		flush := func(end int) {
			if start >= 0 && end-start >= 5 {
				out[i] = append(out[i], ents.Span{Start: start, End: end, Label: "concept or term", Score: 0.9})
			}
			start = -1
		}
		for j, r := range t {
			switch {
			case start < 0 && unicode.IsUpper(r):
				start = j
			case start >= 0 && !unicode.IsLetter(r) && !unicode.IsDigit(r):
				flush(j)
			}
		}
		flush(len(t))
	}
	return out, nil
}

// newStore is a store/local store of a fresh temporary folder, closed when
// the test ends.
func newStore(t testing.TB) store.Store {
	t.Helper()
	return folderStore(t, t.TempDir())
}

// folderStore is the store/local store of the folder dir, closed when the
// test ends.
func folderStore(t testing.TB, dir string) store.Store {
	t.Helper()
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	return st
}

// openOn opens an empty workspace on st, closed when the test ends.
func openOn(t testing.TB, st store.Store) *knowledge.Workspace {
	t.Helper()
	ws, err := knowledge.Open(ctx, st, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close(ctx) })
	return ws
}

// newWS is a workspace on a local store whose root is read as knowledge, with the parser engine.
func newWS(t *testing.T) (*knowledge.Workspace, *parser.Engine) {
	t.Helper()
	return newWSOn(t, newStore(t))
}

// newWSOn is newWS on the store st.
func newWSOn(t *testing.T, st store.Store) (*knowledge.Workspace, *parser.Engine) {
	t.Helper()
	ws := openOn(t, st)
	eng, err := parser.NewEngine(nil)
	require.NoError(t, err)
	require.NoError(t, ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	return ws, eng
}

func put(t *testing.T, ws *knowledge.Workspace, p, text string) {
	t.Helper()
	_, err := ws.Put(ctx, p, []byte(text), "")
	require.NoError(t, err)
}

// putAll puts the files in path order.
func putAll(t *testing.T, ws *knowledge.Workspace, files map[string]string) {
	t.Helper()
	for _, p := range sortedKeys(files) {
		put(t, ws, p, files[p])
	}
}

func build(t *testing.T, ws *knowledge.Workspace, eng *parser.Engine, m feedtest.Extractor) Report {
	t.Helper()
	lvl := catalog.LevelStruct
	if m != nil {
		lvl = catalog.LevelEnts
	}
	return buildAt(t, ws, eng, m, func(string) string { return lvl })
}

// buildAt builds with the density level of each path given by level. It plays the application: m is the extractor in use (nil: none); the build lists the atoms
// without entities, m reads them, and a second build weaves the entities in. The report is the first build's (what the run found and derived); the state afterwards is complete.
func buildAt(t *testing.T, ws *knowledge.Workspace, eng *parser.Engine, m feedtest.Extractor, level func(string) string) Report {
	t.Helper()
	sig := ""
	if m != nil {
		sig = m.Sig()
	}
	require.NoError(t, feed.UpdateEntity(ctx, ws, sig))
	rep, err := Build(ctx, ws, Options{Engine: eng, Level: level})
	require.NoError(t, err)
	if m != nil {
		n, err := feedtest.FillEntities(ctx, ws, m)
		require.NoError(t, err)
		if n > 0 {
			rep2, err := Build(ctx, ws, Options{Engine: eng, Level: level})
			require.NoError(t, err)
			// what the run found and derived is the first build's; the totals of the graph, the communities and the entities left open are the final state's
			rep.Sync.Live, rep.Sync.Entities, rep.Sync.Windows, rep.Sync.Nodes, rep.Sync.Edges = rep2.Sync.Live, rep2.Sync.Entities, rep2.Sync.Windows, rep2.Sync.Nodes, rep2.Sync.Edges
			rep.Sync.SegSeq, rep.Sync.SegBytes = rep2.Sync.SegSeq, rep2.Sync.SegBytes
			if rep2.CommRan && !(rep.CommRan && rep.Comm.Warm) { // an incremental change keeps its warm start; otherwise the final partition counts
				rep.Comm, rep.CommRan = rep2.Comm, true
			}
		}
	}
	return rep
}

// snap is the counters and pairs of a graph, in a form two workspaces can be compared by.
type snap struct {
	Ents  map[string]string // key -> "atoms/blobs/typ/origin/score"
	Edges map[string]string // "a|b" -> "windows/blobs"
	Wins  int64
	Blobs int
}

// snapshot reads the counters and the pairs of the current graph.
func snapshot(t *testing.T, ws *knowledge.Workspace) snap {
	t.Helper()
	s := snap{Ents: map[string]string{}, Edges: map[string]string{}}
	require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		rows, err := tx.ScanRows(ws.RootID, catalog.TableEntity, catalog.RowFilter{})
		require.NoError(t, err)
		for _, r := range rows {
			e, err := catalog.GetEntity(tx, ws.RootID, r.Key)
			require.NoError(t, err)
			s.Ents[e.Key] = fmt.Sprintf("%d/%d/%s/%s/%.3f", e.Atoms, e.Blobs, e.Typ, e.Origin, e.Score)
		}
		return nil
	}))
	g, err := Open(ctx, ws)
	require.NoError(t, err)
	defer g.Close()
	s.Wins, s.Blobs = g.State.Windows, g.State.Blobs
	if g.Seg != nil {
		for i := 0; i < g.Seg.N(); i++ {
			nbr, cnt, nbl := g.Seg.Row(i)
			for k, j := range nbr {
				if int(j) > i {
					s.Edges[g.Seg.Key(i)+"|"+g.Seg.Key(int(j))] = fmt.Sprintf("%d/%d", cnt[k], nbl[k])
				}
			}
		}
	}
	return s
}

// mentions reads the mention set of the blob of text.
func mentions(t *testing.T, ws *knowledge.Workspace, text string) catalog.MentionSet {
	t.Helper()
	var ms catalog.MentionSet
	require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		ms, err = catalog.GetMentions(tx, ws.RootID, blob.Sum([]byte(text)))
		return err
	}))
	return ms
}

// topicDoc writes a document about one topic: paragraphs naming 3-5 terms of
// the topic (and now and then one of the next topic), so terms of a topic
// co-occur and topics are separate communities.
func topicDoc(topic, doc, paras int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nTitle: Doc T%d D%d\n---\n\n# Doc T%d D%d\n\n", topic, doc, topic, doc)
	for p := 0; p < paras; p++ {
		n := 3 + (doc+p)%3
		var words []string
		for i := 0; i < n; i++ {
			words = append(words, fmt.Sprintf("Term%c%02d", 'A'+topic, (doc*3+p*2+i*5)%100))
		}
		if p%13 == 12 {
			words = append(words, fmt.Sprintf("Term%c%02d", 'A'+(topic+1)%8, (doc+p)%100))
		}
		fmt.Fprintf(&b, "dieser absatz handelt von %s und weiteren Dingen, die hier nicht stehen sollen.\n\n", strings.Join(words, ", "))
	}
	return b.String()
}

// corpus is topics x docs topic documents of paras paragraphs.
func corpus(topics, docs, paras int) map[string]string {
	m := map[string]string{}
	for tp := 0; tp < topics; tp++ {
		for d := 0; d < docs; d++ {
			m[fmt.Sprintf("t%d/d%02d.md", tp, d)] = topicDoc(tp, d, paras)
		}
	}
	return m
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// headingLine is a Markdown heading line.
var headingLine = regexp.MustCompile(`^#{1,6}[ \t]+\S`)

// shortestAtom is ents' minAtomRunes: a block of text shorter than this is not an
// atom (too little to read).
const shortestAtom = 12

func TestBuild(t *testing.T) {
	t.Run("the level is required", func(t *testing.T) {
		ws, eng := newWS(t)
		_, err := Build(ctx, ws, Options{Engine: eng})
		assert.ErrorContains(t, err, "Options.Level is required")
	})

	t.Run("an unknown level is an error", func(t *testing.T) {
		ws, eng := newWS(t)
		put(t, ws, "a.md", topicDoc(0, 0, 2))
		_, err := Build(ctx, ws, Options{Engine: eng, Level: func(string) string { return "dense" }})
		assert.ErrorContains(t, err, `unknown level "dense"`)
	})

	t.Run("an incremental update equals a build from scratch", func(t *testing.T) {
		files := corpus(4, 6, 12)
		ws, eng := newWS(t)
		putAll(t, ws, files)
		m := &fakeModel{}
		rep := build(t, ws, eng, m)
		require.True(t, rep.Sync.Full)
		assert.Equal(t, 24, rep.KnowDocs)
		assert.Equal(t, 24, rep.Sync.Added)
		first := snapshot(t, ws)
		require.NotEmpty(t, first.Edges)
		require.NotEmpty(t, first.Ents)

		before := m.texts
		rep = build(t, ws, eng, m)
		assert.False(t, rep.Sync.Full, "nothing changed: nothing is done")
		assert.Equal(t, 0, rep.Derived, "every blob has its mention set")
		assert.Equal(t, before, m.texts, "the model is not asked again")
		assert.Equal(t, 0, rep.Sync.Added+rep.Sync.Retracted)
		assert.Equal(t, first, snapshot(t, ws))

		// change one file: its old contribution is subtracted, the new one added
		files["t1/d03.md"] = topicDoc(1, 3, 12) + "\nZusatz TermZnew und TermZalt kommen hinzu, TermZnew TermZalt.\n"
		put(t, ws, "t1/d03.md", files["t1/d03.md"])
		rep = build(t, ws, eng, m)
		assert.False(t, rep.Sync.Full, "a changed file is an incremental update")
		assert.Equal(t, 1, rep.Derived)
		assert.Equal(t, 1, rep.Sync.Added)
		assert.Equal(t, 1, rep.Sync.Retracted)
		second := snapshot(t, ws)
		assert.NotEqual(t, first.Ents, second.Ents)
		assert.Contains(t, second.Ents, "c:termznew")

		// delete one file (its blob loses its last entry)
		delete(files, "t2/d00.md")
		_, err := ws.Delete(ctx, "t2/d00.md")
		require.NoError(t, err)
		rep = build(t, ws, eng, m)
		assert.False(t, rep.Sync.Full)
		assert.Equal(t, 1, rep.Sync.Retracted)
		assert.Equal(t, 0, rep.Sync.Added)

		files["t0/new.md"] = topicDoc(0, 40, 10)
		put(t, ws, "t0/new.md", files["t0/new.md"])
		// renaming a file (the new name first, then the old one goes) keeps its blob: no work
		files["t3/moved.md"] = files["t3/d05.md"]
		put(t, ws, "t3/moved.md", files["t3/moved.md"])
		delete(files, "t3/d05.md")
		_, err = ws.Delete(ctx, "t3/d05.md")
		require.NoError(t, err)
		// two paths with the same bytes: one blob, counted once
		files["t3/copy.md"] = files["t3/moved.md"]
		put(t, ws, "t3/copy.md", files["t3/copy.md"])
		rep = build(t, ws, eng, m)
		assert.False(t, rep.Sync.Full)
		assert.Equal(t, 1, rep.Sync.Added, "only the new file's blob is new")
		assert.Equal(t, 0, rep.Sync.Retracted)
		incremental := snapshot(t, ws)

		ws2, eng2 := newWS(t)
		putAll(t, ws2, files)
		rep2 := build(t, ws2, eng2, &fakeModel{})
		require.True(t, rep2.Sync.Full)
		scratch := snapshot(t, ws2)
		assert.Equal(t, scratch.Wins, incremental.Wins, "windows")
		assert.Equal(t, scratch.Blobs, incremental.Blobs, "blobs")
		assert.Equal(t, scratch.Ents, incremental.Ents, "entity counters")
		assert.Equal(t, scratch.Edges, incremental.Edges, "pair counts")
		assert.NotContains(t, incremental.Ents, "c:termznew2")

		// a vanished entity leaves no row and no node
		_, err = ws.Delete(ctx, "t1/d03.md")
		require.NoError(t, err)
		build(t, ws, eng, m)
		s := snapshot(t, ws)
		assert.NotContains(t, s.Ents, "c:termznew")
		assert.NotContains(t, s.Ents, "c:termzalt")
		for e := range s.Edges {
			assert.NotContains(t, e, "termznew")
		}
	})

	t.Run("the objects live in the blob store of the store", func(t *testing.T) {
		files := corpus(3, 4, 12)
		local, eng := newWS(t)
		putAll(t, local, files)
		build(t, local, eng, &fakeModel{})
		want := snapshot(t, local)

		ws, _ := newWSOn(t, newStore(t))
		putAll(t, ws, files)
		rep := build(t, ws, eng, &fakeModel{})
		require.True(t, rep.CommRan)
		got := snapshot(t, ws)
		assert.Equal(t, want.Ents, got.Ents)
		assert.Equal(t, want.Edges, got.Edges)

		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		for _, h := range []string{st.Seg, st.Part, st.PartSegObj} {
			ok, err := ws.Blobs.Has(ctx, h)
			require.NoError(t, err)
			assert.True(t, ok, "object %s is in the blob store", h)
		}
		// a change replaces the segment; the old one is removed once the partition no longer needs it
		put(t, ws, "t1/d02.md", files["t1/d02.md"]+"\nZusatz TermZq und TermZq2 kommen hinzu, TermZq TermZq2.\n")
		build(t, ws, eng, &fakeModel{})
		st2, err := loadState(ctx, ws)
		require.NoError(t, err)
		assert.NotEqual(t, st.Seg, st2.Seg)
		ok, err := ws.Blobs.Has(ctx, st.Seg)
		require.NoError(t, err)
		assert.False(t, ok, "the previous segment object is gone")
		g, err := Open(ctx, ws)
		require.NoError(t, err)
		assert.NotNil(t, g.Seg)
		assert.NotNil(t, g.Part)
		g.Close()
	})
	t.Run("a document is read from the project folder while the file there is the blob", func(t *testing.T) {
		st := newStore(t)
		ws, eng := newWSOn(t, st)
		text := "# Vertrag\n\nDer Vermieter uebergibt die Wohnung.\n"
		require.NoError(t, st.Write(ctx, "proj/a.md", []byte(text)))
		r, err := ws.Put(ctx, "a.md", []byte(text), "")
		require.NoError(t, err)
		// the blob store's copy is broken: only the project file can serve the bytes
		require.NoError(t, st.Write(ctx, ".miner/knowledge/blobs/"+r.Blob[:2]+"/"+r.Blob, []byte("broken")))
		ws2, _ := newWSOn(t, newStore(t))
		_, err = ws2.Put(ctx, "a.md", []byte(text), "")
		require.NoError(t, err)
		require.NoError(t, ws2.Project.Write(ctx, ".miner/knowledge/blobs/"+r.Blob[:2]+"/"+r.Blob, []byte("broken")))
		_, err = Build(ctx, ws2, Options{Dir: "proj", Engine: eng, Level: func(string) string { return catalog.LevelStruct }})
		assert.Error(t, err, "without the project file the broken blob is read")
		_, err = Build(ctx, ws, Options{Dir: "proj", Engine: eng, Level: func(string) string { return catalog.LevelStruct }})
		assert.NoError(t, err)
	})

	t.Run("a code file stores its declarations, calls, imports and chunks", func(t *testing.T) {
		ws, eng := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "src", knowledge.Attrs{Pipeline: catalog.PipelineCode}))
		src := "package alpha\n\nimport (\n\t\"fmt\"\n\t\"example.com/beta\"\n)\n\n// Run prints the total of an order.\nfunc Run(xs []int) {\n\tfmt.Println(Sum(xs))\n\tbeta.Log(\"run\")\n}\n\n" +
			"// Sum adds the numbers up and returns the total of all of them for the caller.\nfunc Sum(xs []int) int {\n\tt := 0\n\tfor _, x := range xs {\n\t\tt += x\n\t}\n\treturn t\n}\n\ntype Box struct{ N int }\n\nfunc (b Box) Get() int { return b.N }\n"
		put(t, ws, "src/alpha/a.go", src)
		rep := build(t, ws, eng, nil)
		assert.Equal(t, 1, rep.CodeDocs)
		ms := mentions(t, ws, src)
		var defs, calls, imps []string
		for _, e := range ms.Edges {
			switch e.Typ {
			case catalog.EdgeDefines:
				defs = append(defs, e.Dst+"/"+e.Qual)
			case catalog.EdgeCalls:
				calls = append(calls, e.Src+">"+e.Qual+"."+e.Dst)
			case catalog.EdgeImports:
				imps = append(imps, e.Dst)
			}
		}
		assert.ElementsMatch(t, []string{"Run/func", "Sum/func", "Box/type", "Box.Get/func"}, defs)
		assert.Contains(t, calls, "Run>.Sum")
		assert.Contains(t, calls, "Run>fmt.Println")
		assert.Contains(t, calls, "Run>beta.Log")
		assert.ElementsMatch(t, []string{"fmt", "example.com/beta"}, imps)
		require.NotEmpty(t, ms.Chunks)
		prev := 0
		for _, c := range ms.Chunks {
			assert.GreaterOrEqual(t, c.Start, prev, "chunks are in order and do not overlap")
			assert.Less(t, c.Start, c.End)
			assert.LessOrEqual(t, c.End, len(src))
			prev = c.End
		}
		for _, m := range ms.Mentions {
			assert.Equal(t, -1, m.Window, "a symbol has no co-occurrence window")
		}
	})

	t.Run("a statute is free text: its headings are the only structure and its atoms tile the text", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("testdata", "statute.md"))
		require.NoError(t, err)
		text := string(data)
		ws, eng := newWS(t)
		put(t, ws, "law/statute.md", text)
		m := &fakeModel{}
		rep := build(t, ws, eng, m)

		back, err := ws.Blobs.Get(ctx, blob.Sum(data))
		require.NoError(t, err)
		require.Equal(t, data, back, "the store returns the very bytes that went in")

		var heads int
		for _, line := range strings.Split(text, "\n") {
			if headingLine.MatchString(line) {
				heads++
			}
		}
		require.Greater(t, heads, 10)
		sections := 0
		for _, n := range rep.Know.ByLevel {
			sections += n
		}
		assert.Equal(t, heads, sections, "every heading line is one section, nothing else is")

		ms := mentions(t, ws, text)
		headingMentions, model := 0, 0
		for _, mn := range ms.Mentions {
			require.LessOrEqual(t, mn.End, len(text))
			assert.False(t, strings.HasPrefix(mn.Key, "norm:"), "there are no norm entities: %s", mn.Key)
			switch mn.Origin {
			case catalog.OriginModel:
				model++
				assert.Equal(t, mn.Raw, strings.TrimSpace(ents.ViewOf(text[mn.Start:mn.End])), "round trip of a model span")
			default:
				headingMentions++
				assert.True(t, strings.HasPrefix(mn.Key, ents.ClassSection+":"), mn.Key)
				assert.Equal(t, "heading", mn.Typ)
				assert.Equal(t, '#', rune(text[mn.Start]), "a grammar mention is a heading line")
			}
		}
		assert.Equal(t, heads, headingMentions, "every heading is one mention")
		assert.Greater(t, model, 20)
		for _, e := range ms.Edges {
			assert.Equal(t, catalog.EdgeContains, e.Typ, "the heading hierarchy is the only exact relation of a text")
		}

		prev, atomBytes := 0, 0
		var gaps [][2]int
		for k, a := range ms.Atoms {
			require.GreaterOrEqual(t, a.Start, prev, "atom %d overlaps its predecessor", k)
			require.Greater(t, a.End, a.Start)
			require.LessOrEqual(t, a.End, len(text))
			assert.Equal(t, ents.HashView(ents.ViewOf(text[a.Start:a.End])), a.Hash, "atom %d", k)
			if a.Start > prev {
				gaps = append(gaps, [2]int{prev, a.Start})
			}
			prev = a.End
			atomBytes += a.End - a.Start
		}
		gaps = append(gaps, [2]int{prev, len(text)})
		assert.Equal(t, len(ms.Atoms), rep.Pub.Atoms)
		front := 3 + strings.Index(text[3:], "\n---") + 4
		// what lies between the atoms is front matter, a heading, blank space or a block too short to be an atom
		for _, gp := range gaps {
			var block strings.Builder
			flush := func() {
				if n := utf8.RuneCountInString(strings.TrimSpace(block.String())); n > 0 {
					assert.Less(t, n, shortestAtom, "text lost between atoms: %q", block.String())
				}
				block.Reset()
			}
			off := gp[0]
			for _, line := range strings.SplitAfter(text[gp[0]:gp[1]], "\n") {
				switch {
				case off < front, headingLine.MatchString(line), strings.TrimSpace(line) == "":
					flush()
				default:
					block.WriteString(line + " ")
				}
				off += len(line)
			}
			flush()
		}
		assert.Greater(t, atomBytes, len(text)*80/100, "the bulk of the text is atoms")

		rep2 := build(t, ws, eng, m)
		assert.Equal(t, 0, rep2.Derived, "the second run does nothing")
		assert.False(t, rep2.Sync.Full)
		assert.False(t, rep2.CommRan)
		assert.Equal(t, rep.Sync.Edges, rep2.Sync.Edges)
	})
}

func TestAddKnow(t *testing.T) {
	t.Run("a first sum takes the second stats", func(t *testing.T) {
		b := OutlineStats{Docs: 2, ByLevel: map[int]int{1: 3}}
		assert.Equal(t, b, addKnow(OutlineStats{}, b))
	})
	t.Run("counts and levels are summed", func(t *testing.T) {
		a := OutlineStats{Docs: 1, Skipped: 2, Sections: 3, Contains: 4, ByLevel: map[int]int{1: 1}}
		b := OutlineStats{Docs: 10, Skipped: 20, Sections: 30, Contains: 40, ByLevel: map[int]int{1: 2, 2: 5}}
		assert.Equal(t, OutlineStats{Docs: 11, Skipped: 22, Sections: 33, Contains: 44, ByLevel: map[int]int{1: 3, 2: 5}}, addKnow(a, b))
	})
}

func TestAddPub(t *testing.T) {
	t.Run("every field is summed", func(t *testing.T) {
		a := PubStats{1, 2, 3, 4, 5, 6, 7, 8, time.Second, time.Millisecond}
		assert.Equal(t, PubStats{2, 4, 6, 8, 10, 12, 14, 16, 2 * time.Second, 2 * time.Millisecond}, addPub(a, a))
	})
}

func TestPublisher_pruneAtoms(t *testing.T) {
	t.Run("lowering every document to struct drops the cache rows of the model", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(1, 2, 4))
		build(t, ws, eng, &fakeModel{})
		rows := func() int {
			var n int
			require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
				rs, err := tx.ScanRows(ws.RootID, catalog.TableAtom, catalog.RowFilter{})
				n = len(rs)
				return err
			}))
			return n
		}
		require.Greater(t, rows(), 0)
		p := &Publisher{WS: ws, Sig: "fake-v1"}
		n, err := p.pruneAtoms(ctx, ws.RootID)
		require.NoError(t, err)
		assert.Zero(t, n, "every cache row is still read by a set of level ents")
		rep := build(t, ws, eng, nil)
		assert.Greater(t, rep.AtomsDropped, 0)
		assert.Zero(t, rows(), "no set above struct is left to read them")
	})
}

func TestUpdateCommunities(t *testing.T) {
	t.Run("nothing to do without a segment", func(t *testing.T) {
		ws, _ := newWS(t)
		var rep Report
		require.NoError(t, updateCommunities(ctx, ws, &rep, defaultParams()))
		assert.False(t, rep.CommRan)
	})
	t.Run("a partition of the current segment is not computed again", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 3, 8))
		build(t, ws, eng, &fakeModel{})
		var rep Report
		require.NoError(t, updateCommunities(ctx, ws, &rep, defaultParams()))
		assert.False(t, rep.CommRan)
	})
	t.Run("a segment newer than the partition gets one", func(t *testing.T) {
		ws, eng := newWS(t)
		putAll(t, ws, corpus(2, 3, 8))
		require.NoError(t, feed.UpdateEntity(ctx, ws, ""))
		_, err := Build(ctx, ws, Options{Engine: eng, Level: func(string) string { return catalog.LevelStruct }, NoCommunities: true})
		require.NoError(t, err)
		var rep Report
		require.NoError(t, updateCommunities(ctx, ws, &rep, defaultParams()))
		assert.True(t, rep.CommRan)
		st, err := loadState(ctx, ws)
		require.NoError(t, err)
		assert.Equal(t, st.SegSeq, st.PartSeg)
		assert.Equal(t, st.Seg, st.PartSegObj)
		assert.Equal(t, int64(len(mustGet(t, ws, st.Part))), rep.FilesBytes.Partition)
	})
}

// mustGet reads an object of the blob store.
func mustGet(t *testing.T, ws *knowledge.Workspace, hash string) []byte {
	t.Helper()
	b, err := ws.Blobs.Get(ctx, hash)
	require.NoError(t, err)
	return b
}

func TestGc(t *testing.T) {
	t.Run("removes the objects the state no longer names and keeps the current ones", func(t *testing.T) {
		ws, _ := newWS(t)
		old, err := ws.Blobs.Put(ctx, []byte("old segment"))
		require.NoError(t, err)
		cur, err := ws.Blobs.Put(ctx, []byte("current segment"))
		require.NoError(t, err)
		require.NoError(t, ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return putState(tx, ws.RootID, State{Seg: cur}) }))
		gc(ctx, ws, State{Seg: old, Part: cur})
		ok, err := ws.Blobs.Has(ctx, old)
		require.NoError(t, err)
		assert.False(t, ok)
		ok, err = ws.Blobs.Has(ctx, cur)
		require.NoError(t, err)
		assert.True(t, ok, "an object the state names stays, whatever it was before")
	})
}

func TestStructureDone(t *testing.T) {
	t.Run("a built document has its structure", func(t *testing.T) {
		ws, eng := newWS(t)
		text := topicDoc(0, 0, 3)
		put(t, ws, "a.md", text)
		assert.False(t, structureDone(ctx, ws, blob.Sum([]byte(text))))
		build(t, ws, eng, nil)
		assert.True(t, structureDone(ctx, ws, blob.Sum([]byte(text))))
	})
	t.Run("an unknown blob has none", func(t *testing.T) {
		ws, _ := newWS(t)
		assert.False(t, structureDone(ctx, ws, "nope"))
	})
}
