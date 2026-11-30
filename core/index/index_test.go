package index

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/feed/feedtest"
	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/core/retr"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var ctx = context.Background()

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

// fakeModel: every capitalised word of 5+ letters is an entity; it counts its work.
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

// fakeEmb: hashed bag of words, unit length; counts the texts it embedded.
type fakeEmb struct {
	dim   int
	texts *int
}

func (f fakeEmb) Sig() string { return "fake-bow" }
func (f fakeEmb) Docs(_ context.Context, ts []string) ([][]float32, error) {
	*f.texts += len(ts)
	out := make([][]float32, len(ts))
	for i, t := range ts {
		v := make([]float32, f.dim)
		for _, w := range retr.Tokens(t) {
			h := fnv.New32a()
			h.Write([]byte(w))
			v[h.Sum32()%uint32(f.dim)]++
		}
		var n float64
		for _, x := range v {
			n += float64(x * x)
		}
		if n == 0 {
			v[0], n = 1, 1
		}
		for j := range v {
			v[j] /= float32(math.Sqrt(n))
		}
		out[i] = v
	}
	return out, nil
}

const statuteText = `---
Title: Testgesetz
jurabk: TG
---

# Buch 1 Allgemeines

## § 1 Kaufvertrag

(1) Der Verkaeufer eines Kaufvertrag muss die Sache uebergeben und das Eigentum verschaffen. Der Kaeufer muss den Kaufpreis zahlen und die Sache abnehmen. Das ist die Pflicht beider Parteien.

## § 2 Mietvertrag

(1) Der Vermieter eines Mietvertrag muss dem Mieter den Gebrauch der Mietsache gewaehren. Der Mieter muss die Miete zahlen. Fuer die Kuendigung gilt § 1 entsprechend und § 3.

## § 3 Kuendigung

(1) Die Kuendigung des Mietvertrag bedarf der Schriftform. Die Kuendigungsfrist betraegt drei Monate zum Ende eines Kalendermonats.
`

const goA = `package alpha

// Compute adds up the prices of an Order and returns the total Price.
func Compute(prices []int) int {
	total := 0
	for _, p := range prices {
		total += p
	}
	return Round(total)
}

// Round rounds a Price to full Units.
func Round(x int) int { return x }
`

const goB = `package beta

import "example.com/alpha"

// Report prints the total Price of an Order for the Customer.
func Report(prices []int) int {
	return alpha.Compute(prices)
}
`

// note writes a document about one topic: paragraphs that name terms of it.
func note(topic, doc, paras int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nTitle: Notiz T%d D%d\n---\n\n# Notiz T%d D%d\n\n", topic, doc, topic, doc)
	for p := 0; p < paras; p++ {
		var words []string
		for i := 0; i < 3+(doc+p)%3; i++ {
			words = append(words, fmt.Sprintf("Term%c%02d", 'A'+topic, (doc*3+p*2+i*5)%30))
		}
		fmt.Fprintf(&b, "dieser absatz handelt von %s und weiteren Dingen, die hier nicht stehen sollen.\n\n", strings.Join(words, ", "))
	}
	return b.String()
}

// write writes the project file p.
func write(t *testing.T, st store.Store, p, c string) {
	t.Helper()
	require.NoError(t, st.Write(ctx, p, []byte(c)))
}

// project writes the files every test indexes into st: a statute, two note folders and Go code.
func project(t *testing.T, st store.Store) store.Store {
	t.Helper()
	write(t, st, "text/tg.md", statuteText)
	for tp := 0; tp < 2; tp++ {
		for d := 0; d < 3; d++ {
			write(t, st, fmt.Sprintf("notes%d/n%d.md", tp, d), note(tp, d, 8))
		}
	}
	write(t, st, "src/alpha/a.go", goA)
	write(t, st, "src/beta/b.go", goB)
	return st
}

// harness runs the index on one workspace.
type harness struct {
	t      *testing.T
	layout db.Layout
	ws     *knowledge.Workspace
	model  *fakeModel
	embed  int // texts the embedder was asked for
}

func (h *harness) run(withModel, withEmbed bool) (Report, error) {
	h.t.Helper()
	database, err := db.New(nil)
	require.NoError(h.t, err)
	symbol := db.NewExcludeSet(true)
	database.Exclude = symbol
	require.NoError(h.t, database.UseLayout(ctx, h.layout))
	h.t.Cleanup(func() { _ = database.Close() })
	o := Options{
		Database:      database,
		SymbolExclude: symbol, ScanExclude: db.NewExcludeSet(false, db.DefaultJunkFilePatterns...),
		DefaultPipeline: catalog.PipelineKnowledge,
	}
	// The harness plays the application in front of the miner: it names the extractor in use, runs the index, reads the atoms the run lists as open with its model and embeds the
	// atoms without a vector, and runs the index again when it handed something in. The report is the first run's (what the run found and derived), except the retrieval index
	// (the final run's: it holds the vectors).
	sig := ""
	if withModel {
		sig = h.model.Sig()
	}
	if err := feed.UpdateEntity(ctx, h.ws, sig); err != nil {
		return Report{}, err
	}
	rep, err := Run(ctx, h.ws, o)
	if err != nil {
		return rep, err
	}
	handed := 0
	if withModel {
		n, err := feedtest.FillEntities(ctx, h.ws, h.model)
		if err != nil {
			return rep, err
		}
		handed += n
	}
	if withEmbed {
		n, err := feedtest.FillVectors(ctx, h.ws, fakeEmb{dim: 32, texts: &h.embed}, "")
		if err != nil {
			return rep, err
		}
		handed += n
	}
	if handed == 0 {
		return rep, nil
	}
	rep2, err := Run(ctx, h.ws, o)
	if err != nil {
		return rep, err
	}
	rep.Embed, rep.EmbedRan, rep.EmbedCurrent, rep.EmbedDropped = rep2.Embed, rep2.EmbedRan || rep.EmbedRan, rep2.EmbedCurrent && !rep.EmbedRan, rep2.EmbedDropped || rep.EmbedDropped
	return rep, nil
}

func (h *harness) must(withModel, withEmbed bool) Report {
	h.t.Helper()
	rep, err := h.run(withModel, withEmbed)
	require.NoError(h.t, err)
	return rep
}

func (h *harness) setup() {
	require.NoError(h.t, h.ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineKnowledge}))
	require.NoError(h.t, h.ws.UpdateAttrs(ctx, "src", knowledge.Attrs{Pipeline: catalog.PipelineCode}))
}

func (h *harness) level(folder, level string) {
	h.t.Helper()
	if level == "" {
		level = knowledge.Inherit
	}
	require.NoError(h.t, h.ws.UpdateAttrs(ctx, folder, knowledge.Attrs{Level: level}))
}

// state is everything the index derives, in a form two workspaces can be compared by.
type state struct {
	Entities map[string]string // entity key -> counters
	Sets     map[string]string // blob -> version of its mention set
	SetHash  map[string]string // blob -> hash of the mention set row
	Contrib  map[string]string // blob -> version counted
	Aliases  map[string]string
	Links    map[string]int
	Pairs    map[string]string
	Windows  int64
	Blobs    int
	Fine     []string // communities as sorted member lists
	Coarse   []string
	Atoms    int    // atom-cache rows
	Retr     string // "" = no retrieval index
}

func stateOf(t *testing.T, ws *knowledge.Workspace) state {
	t.Helper()
	s := state{Entities: map[string]string{}, Sets: map[string]string{}, SetHash: map[string]string{}, Contrib: map[string]string{},
		Links: map[string]int{}, Pairs: map[string]string{}}
	require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		ents, err := tx.ScanRows(ws.RootID, catalog.TableEntity, catalog.RowFilter{})
		require.NoError(t, err)
		for _, r := range ents {
			e, err := catalog.GetEntity(tx, ws.RootID, r.Key)
			require.NoError(t, err)
			s.Entities[e.Key] = fmt.Sprintf("%d/%d/%s/%s/%.3f", e.Atoms, e.Blobs, e.Typ, e.Origin, e.Score)
		}
		rows, err := tx.ScanRows(ws.RootID, catalog.TableMention, catalog.RowFilter{})
		require.NoError(t, err)
		for _, r := range rows {
			h := sha256.Sum256(r.Val)
			s.SetHash[r.Key] = hex.EncodeToString(h[:6])
		}
		rows, err = tx.ScanRows(ws.RootID, catalog.TableMeta, catalog.RowFilter{Prefix: "v/"})
		require.NoError(t, err)
		for _, r := range rows {
			s.Sets[strings.TrimPrefix(r.Key, "v/")] = string(r.Val)
		}
		rows, err = tx.ScanRows(ws.RootID, catalog.TableMeta, catalog.RowFilter{Prefix: "c/"})
		require.NoError(t, err)
		for _, r := range rows {
			s.Contrib[strings.TrimPrefix(r.Key, "c/")] = string(r.Val)
		}
		s.Aliases, err = catalog.ScanAliases(tx, ws.RootID)
		require.NoError(t, err)
		ar, err := tx.ScanRows(ws.RootID, catalog.TableAtom, catalog.RowFilter{})
		require.NoError(t, err)
		s.Atoms = len(ar)
		ls, err := tx.ScanLinks(ws.RootID, catalog.LinkFilter{})
		require.NoError(t, err)
		for _, l := range ls {
			if l.Typ != "supersedes" { // the version history of a changed file is a record, not a derivation
				s.Links[l.Typ]++
			}
		}
		if m, err := catalog.GetMeta(tx, ws.RootID, retr.MetaKey); err == nil && m != "" {
			s.Retr = m
		}
		return nil
	}))
	g, err := graph.Open(ctx, ws)
	require.NoError(t, err)
	defer g.Close()
	s.Windows, s.Blobs = g.State.Windows, g.State.Blobs
	if g.Seg != nil {
		for i := 0; i < g.Seg.N(); i++ {
			nbr, cnt, nbl := g.Seg.Row(i)
			for k, j := range nbr {
				if int(j) > i {
					s.Pairs[g.Seg.Key(i)+"|"+g.Seg.Key(int(j))] = fmt.Sprintf("%d/%d", cnt[k], nbl[k])
				}
			}
		}
		for _, lv := range []string{"fine", "coarse"} {
			var groups []string
			for _, c := range g.Communities(lv, 1<<20) {
				ms := append([]string{}, c.Members...)
				sort.Strings(ms)
				groups = append(groups, strings.Join(ms, ";"))
			}
			sort.Strings(groups)
			if lv == "fine" {
				s.Fine = groups
			} else {
				s.Coarse = groups
			}
		}
	}
	return s
}

// newHarness is a harness on the project in st whose miner data lives in the data folder
// .miner/<tag>: every harness of a project has a workspace and an index of its own, and the walk
// skips all of them (the data folders share the top folder .miner).
func newHarness(t *testing.T, st store.Store, tag string) *harness {
	t.Helper()
	layout := db.Layout{Store: st, Dir: ".miner/" + tag, Cache: t.TempDir()}
	h := &harness{t: t, layout: layout, ws: openWS(t, layout), model: &fakeModel{}}
	h.setup()
	return h
}

// The stage change contract. After every step the state equals the state a fresh
// workspace reaches from the final folder and the final levels in one run:
// raising computes what is missing, lowering retracts what the higher levels
// derived (entities of the model, cache rows, the retrieval index), the counters,
// pairs, communities and the index are the same.
func stageContract(t *testing.T, st store.Store) {
	project(t, st)
	inc := newHarness(t, st, "inc")
	refs := 0

	reference := func(t *testing.T, levels map[string]string) state {
		t.Helper()
		refs++
		ref := newHarness(t, st, fmt.Sprintf("ref%d", refs))
		for f, l := range levels {
			ref.level(f, l)
		}
		ref.must(true, true)
		return stateOf(t, ref.ws)
	}
	same := func(t *testing.T, want, got state, atoms bool) {
		t.Helper()
		if !atoms {
			want.Atoms, got.Atoms = 0, 0
		}
		assert.Equal(t, want.Entities, got.Entities, "entity rows")
		assert.Equal(t, want.Sets, got.Sets, "versions of the mention sets")
		assert.Equal(t, want.SetHash, got.SetHash, "mention sets")
		assert.Equal(t, want.Contrib, got.Contrib, "counted versions")
		assert.Equal(t, want.Aliases, got.Aliases)
		assert.Equal(t, want.Links, got.Links, "structure links")
		assert.Equal(t, want.Pairs, got.Pairs, "pairs of the segment")
		assert.Equal(t, want.Windows, got.Windows)
		assert.Equal(t, want.Blobs, got.Blobs)
		assert.Equal(t, want.Fine, got.Fine, "fine communities")
		assert.Equal(t, want.Coarse, got.Coarse, "coarse communities")
		assert.Equal(t, want.Atoms, got.Atoms, "atom cache rows")
		assert.Equal(t, want.Retr, got.Retr, "retrieval index")
	}
	levels := map[string]string{}
	step := func(t *testing.T, folder, level string) Report {
		t.Helper()
		inc.level(folder, level)
		if level == "" {
			delete(levels, folder)
		} else {
			levels[folder] = level
		}
		return inc.must(true, true)
	}

	t.Run("struct: no model, no embedder, no atom cache, no retrieval index", func(t *testing.T) {
		rep := inc.must(false, false)
		assert.Equal(t, 0, inc.model.texts)
		assert.Equal(t, 0, inc.embed)
		assert.Equal(t, 9, rep.Levels["struct"], "7 outline documents and 2 source files, all at struct")
		s := stateOf(t, inc.ws)
		assert.Zero(t, s.Atoms)
		assert.Empty(t, s.Retr)
		for _, v := range s.Sets {
			assert.True(t, strings.HasSuffix(v, "|none"), "a struct set holds the grammar only: %s", v)
		}
		for k := range s.Entities {
			assert.False(t, strings.HasPrefix(k, "c:"), "no model entities at level struct: %s", k)
		}
		same(t, reference(t, nil), s, true)
	})

	t.Run("idle run touches neither model nor embedder", func(t *testing.T) {
		before := *inc.model
		n := inc.embed
		rep := inc.must(true, true)
		assert.Equal(t, before, *inc.model)
		assert.Equal(t, n, inc.embed)
		assert.Equal(t, 0, rep.Graph.Derived)
		assert.False(t, rep.Graph.Sync.Full)
		assert.Equal(t, 0, rep.Code.Scan.Hashed)
	})

	t.Run("raise notes0 to ents: only its atoms are read, the rest is current", func(t *testing.T) {
		rep := step(t, "notes0", "ents")
		assert.Equal(t, 3, rep.Graph.Derived)
		assert.Equal(t, 3, rep.Graph.Completed, "re-derived from the stored sets, no parse")
		assert.Equal(t, 0, rep.Graph.Know.Docs, "nothing is parsed twice")
		assert.Greater(t, inc.model.texts, 0)
		assert.True(t, rep.Graph.Sync.Full, "a changed set recounts")
		assert.False(t, rep.EmbedRan)
		s := stateOf(t, inc.ws)
		assert.Empty(t, s.Retr, "ents has no retrieval index")
		same(t, reference(t, levels), s, true)
	})

	t.Run("raise text to embed: the retrieval index holds only the embed folders", func(t *testing.T) {
		rep := step(t, "text", "embed")
		assert.True(t, rep.EmbedRan)
		assert.Equal(t, 1, rep.Embed.Blobs)
		assert.Greater(t, inc.embed, 0)
		s := stateOf(t, inc.ws)
		assert.NotEmpty(t, s.Retr)
		same(t, reference(t, levels), s, true)
		n := inc.embed
		rep = inc.must(true, true)
		assert.True(t, rep.EmbedCurrent)
		assert.Equal(t, n, inc.embed, "the index inputs did not change: no embedding")
	})

	t.Run("raise src to embed too: more blobs in the index", func(t *testing.T) {
		rep := step(t, "src", "embed")
		assert.True(t, rep.EmbedRan)
		assert.Equal(t, 3, rep.Embed.Blobs)
		same(t, reference(t, levels), stateOf(t, inc.ws), true)
	})

	t.Run("lower notes0 to struct: its model entities and cache rows are retracted", func(t *testing.T) {
		rep := step(t, "notes0", "struct")
		assert.Equal(t, 3, rep.Graph.Lowered)
		assert.Greater(t, rep.Graph.AtomsDropped, 0)
		assert.Equal(t, 0, rep.Graph.Know.Docs)
		same(t, reference(t, levels), stateOf(t, inc.ws), true)
	})

	t.Run("lower text to ents: the index only has the code left", func(t *testing.T) {
		rep := step(t, "text", "ents")
		assert.True(t, rep.EmbedRan)
		assert.Equal(t, 2, rep.Embed.Blobs)
		same(t, reference(t, levels), stateOf(t, inc.ws), true)
	})

	t.Run("lower src to ents: no embed folder, the index is retracted", func(t *testing.T) {
		rep := step(t, "src", "ents")
		assert.True(t, rep.EmbedDropped)
		s := stateOf(t, inc.ws)
		assert.Empty(t, s.Retr)
		same(t, reference(t, levels), s, true)
	})

	t.Run("a file is deleted and another changed; the state equals a fresh run", func(t *testing.T) {
		require.NoError(t, st.Delete(ctx, "notes1/n0.md"))
		write(t, st, "text/tg.md", statuteText+"\n## § 4 Pacht\n\n(1) Der Pachtvertrag ist wie der Mietvertrag zu behandeln, siehe § 2.\n")
		rep := inc.must(true, true)
		assert.False(t, rep.Graph.Sync.Full, "a content change is retracted and added, not recounted")
		want := reference(t, levels)
		same(t, want, stateOf(t, inc.ws), false) // the atom cache keeps the answers of the changed document
	})

	t.Run("lower everything to struct: nothing of the higher levels is left", func(t *testing.T) {
		for _, f := range []string{"text", "src", "notes1"} {
			inc.level(f, "struct")
			levels[f] = "struct"
		}
		rep := inc.must(false, false)
		s := stateOf(t, inc.ws)
		assert.Zero(t, s.Atoms, "no cache rows without a document at level ents")
		assert.Empty(t, s.Retr)
		assert.Greater(t, rep.Graph.Lowered, 0)
		for _, v := range s.Sets {
			assert.True(t, strings.HasSuffix(v, "|none"), v)
		}
		same(t, reference(t, levels), s, true)
	})

	t.Run("raise again to embed gives the same state as before", func(t *testing.T) {
		for _, f := range []string{"text", "src", "notes0", "notes1"} {
			inc.level(f, "embed")
			levels[f] = "embed"
		}
		inc.must(true, true)
		same(t, reference(t, levels), stateOf(t, inc.ws), true)
	})
}

// handRecall hands in rows of width 4 for every atom of scope that has none under sig, and the background rows of sig.
func handRecall(t *testing.T, ws *knowledge.Workspace, sig string, scope model.RowFilter) {
	t.Helper()
	scope.Sig, scope.Pending = sig, true
	pending, err := feed.ListRow(ctx, ws, scope)
	require.NoError(t, err)
	var items []feed.AtomRows
	for i, a := range pending {
		items = append(items, feed.AtomRows{Atom: a, Tokens: []int32{1, 2}, Rows: []float32{float32(i), 1, 0, 2, 1, float32(i % 3), 3, 0}})
	}
	_, err = feed.CreateRow(ctx, ws, sig, items)
	require.NoError(t, err)
	require.NoError(t, recall.CreateBackground(ctx, ws, sig, []int32{7}, []float32{1, 1, 1, 1}))
}

func TestRecallCloud(t *testing.T) {
	h := newHarness(t, project(t, newStore(t)), "x")
	h.must(false, false)
	scope := model.RowFilter{Prefix: "notes0"}

	t.Run("does nothing when nothing is configured", func(t *testing.T) {
		rep, pending, err := recallCloud(ctx, h.ws)
		require.NoError(t, err)
		assert.Equal(t, recall.Report{}, rep)
		assert.Empty(t, pending)
	})

	require.NoError(t, recall.UpdateRecall(ctx, h.ws, "sig", scope))

	t.Run("waits for the background rows", func(t *testing.T) {
		_, pending, err := recallCloud(ctx, h.ws)
		require.NoError(t, err)
		assert.Contains(t, pending, "background")
	})

	t.Run("waits for the rows of the atoms", func(t *testing.T) {
		require.NoError(t, recall.CreateBackground(ctx, h.ws, "sig", []int32{7}, []float32{1, 1, 1, 1}))
		_, pending, err := recallCloud(ctx, h.ws)
		require.NoError(t, err)
		assert.Contains(t, pending, "atoms have no rows")
	})

	t.Run("builds the cloud once everything is handed in, then keeps it", func(t *testing.T) {
		handRecall(t, h.ws, "sig", scope)
		rep, pending, err := recallCloud(ctx, h.ws)
		require.NoError(t, err)
		assert.Empty(t, pending)
		assert.True(t, rep.Built)
		assert.Positive(t, rep.Units)
		rep, _, err = recallCloud(ctx, h.ws)
		require.NoError(t, err)
		assert.True(t, rep.Current)
	})
}

func TestRun(t *testing.T) {
	t.Run("stage changes equal a fresh run", func(t *testing.T) { stageContract(t, newStore(t)) })
	t.Run("a folder outside the project is refused", func(t *testing.T) {
		h := newHarness(t, project(t, newStore(t)), "x")
		_, err := Run(ctx, h.ws, Options{Dir: "../outside", Database: newDB(t, h.layout)})
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("keeps the recall cloud of the configured signature", func(t *testing.T) {
		h := newHarness(t, project(t, newStore(t)), "x")
		h.must(false, false)
		scope := model.RowFilter{Prefix: "notes1"}
		require.NoError(t, recall.UpdateRecall(ctx, h.ws, "sig", scope))
		rep := h.must(false, false)
		assert.NotEmpty(t, rep.RecallPending)
		handRecall(t, h.ws, "sig", scope)
		rep = h.must(false, false)
		assert.True(t, rep.Recall.Built)
		assert.Empty(t, rep.RecallPending)
		rep = h.must(false, false)
		assert.True(t, rep.Recall.Current, "nothing changed: no build")
	})
	t.Run("a level without a model handed in reports the open atoms", func(t *testing.T) {
		st := project(t, newStore(t))
		h := newHarness(t, st, "x")
		h.level("notes0", "embed")
		rep, err := h.run(false, false)
		require.NoError(t, err)
		assert.True(t, rep.EmbedRan, "the retrieval index exists (BM25, exact channel)")
		assert.Equal(t, rep.Embed.Chunks, rep.Embed.Open, "no vector yet: every chunk is open")
		assert.Zero(t, rep.Embed.Vectors)
		pv, err := feed.ListVector(ctx, h.ws, model.VectorFilter{Sig: "fake-bow"})
		require.NoError(t, err)
		assert.NotEmpty(t, pv, "the atoms that wait for a vector are listed")
		h.level("notes0", "")
		_, err = h.run(false, false)
		assert.NoError(t, err)
	})
	t.Run("text files in a code folder are read as knowledge", func(t *testing.T) {
		st := newStore(t)
		write(t, st, "main.go", "package main\n\n// Zanzibar starts the server.\nfunc Zanzibar() {}\n")
		write(t, st, "README.md", "# Project\n\nThe quokka protocol is how shelves talk to the warehouse. Every quokka message carries a shelf number and a pallet count.\n")
		write(t, st, "NOTES.txt", "Notes\n\nThe narwhal handshake is how two warehouses agree on a transfer. Each narwhal handshake carries a manifest of pallets.\n")
		write(t, st, "coder.json", "{\n  \"model\": \"gemma-axolotl\",\n  \"knowledge\": {\n    \"embed\": \"embeddinggemma-pangolin\"\n  }\n}\n")
		write(t, st, "Makefile", "build:\n\tgo build -o bin/ocelot ./...\n\ntest:\n\tgo test ./...\n")
		write(t, st, "logo.bin", "GIF89a\x00\x01\x00\x02binary-payload-with-nul-bytes\x00\x00")
		write(t, st, "dump.csv", strings.Repeat("row,with,some,data,for,a,table\n", 40000)) // above maxTextFile
		h := newHarness(t, st, "x")
		require.NoError(t, h.ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineCode})) // the harness starts with knowledge at the root
		h.level("", "embed")

		rep, err := h.run(false, false)
		require.NoError(t, err)
		assert.True(t, rep.EmbedRan)

		pipelines := map[string]string{}
		require.NoError(t, h.ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			es, err := tx.ScanEntries(h.ws.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
			for _, e := range es {
				pipelines[e.Path] = e.PipelineEff
			}
			return err
		}))
		assert.Equal(t, catalog.PipelineCode, pipelines["main.go"])
		assert.Equal(t, catalog.PipelineKnowledge, pipelines["README.md"], "a document next to code is read as knowledge")
		assert.Equal(t, catalog.PipelineKnowledge, pipelines["NOTES.txt"], ".txt is read like markdown")
		assert.Equal(t, catalog.PipelineKnowledge, pipelines["coder.json"], "a file no grammar knows is free text")
		assert.Equal(t, catalog.PipelineKnowledge, pipelines["Makefile"], "so is a file without an extension")
		for _, f := range []string{"logo.bin", "dump.csv"} {
			_, has := pipelines[f]
			assert.False(t, has, "%s is a binary or too big: it is not in the catalog", f)
		}

		pv, err := feed.ListVector(ctx, h.ws, model.VectorFilter{Sig: "fake-bow"})
		require.NoError(t, err)
		paths := map[string]bool{}
		for _, a := range pv {
			paths[a.Path] = true
		}
		assert.True(t, paths["README.md"], "the README has atoms in the retrieval index (paths: %v)", paths)
		assert.True(t, paths["NOTES.txt"], "so has the .txt")
		assert.True(t, paths["coder.json"], "and the config file")
		assert.True(t, paths["Makefile"], "and the Makefile")
		assert.False(t, paths["logo.bin"])
		assert.True(t, paths["main.go"], "and the code")

		_, err = h.run(false, false) // a second run changes nothing
		require.NoError(t, err)
	})
	t.Run("an ingested document survives the folder scan", func(t *testing.T) {
		st := newStore(t)
		write(t, st, "main.go", "package main\n\n// Zanzibar starts the server.\nfunc Zanzibar() {}\n")
		h := newHarness(t, st, "x")
		require.NoError(t, h.ws.UpdateAttrs(ctx, "", knowledge.Attrs{Pipeline: catalog.PipelineCode}))
		h.level("", "embed")

		atoms := []string{
			"To find a file by its name, run find NAME with a part of the name, so find README shows every README of the project.",
			"To read one function by its name run query function NAME, which shows its source and where it lives in the project.",
		}
		ing := &ingest.Ingester{WS: h.ws}
		_, err := ing.CreateDoc(ctx, "skills", ingest.Doc{Origin: "tool", Atoms: []ingest.Atom{{Text: atoms[0]}, {Text: atoms[1]}}})
		require.NoError(t, err)

		for run := 1; run <= 2; run++ {
			_, err = h.run(false, false)
			require.NoError(t, err, "run %d", run)
			pv, err := feed.ListVector(ctx, h.ws, model.VectorFilter{Sig: "fake-bow"})
			require.NoError(t, err)
			got := map[string]bool{}
			for _, a := range pv {
				if a.Path == "skills/tool.md" {
					got[a.Text] = true
				}
			}
			assert.Equal(t, map[string]bool{atoms[0]: true, atoms[1]: true}, got, "run %d: the two atoms that were handed in, as they were", run)
		}
		origins, err := ing.ListDoc(ctx, "skills")
		require.NoError(t, err)
		assert.Equal(t, []string{"tool"}, origins)
	})
	t.Run("a blob of two folders takes the highest level", func(t *testing.T) {
		st := project(t, newStore(t))
		write(t, st, "notes1/copy.md", note(0, 0, 8)) // the same bytes as notes0/n0.md
		h := newHarness(t, st, "x")
		h.level("notes0", "ents")
		rep := h.must(true, false)
		assert.Equal(t, 3, rep.Levels["ents"], "the shared blob is one document at ents")
		vers := stateOf(t, h.ws).Sets
		var model int
		for _, v := range vers {
			if !strings.HasSuffix(v, "|none") {
				model++
			}
		}
		assert.Equal(t, 3, model, "n0 (shared), n1, n2 of notes0 have the model's version")
		h.level("notes0", "struct")
		rep = h.must(false, false)
		assert.Equal(t, 3, rep.Graph.Lowered)
		assert.Zero(t, stateOf(t, h.ws).Atoms)
	})
	t.Run("the level of a folder is inherited and journaled", func(t *testing.T) {
		st := project(t, newStore(t))
		h := newHarness(t, st, "x")
		h.level("", "ents")
		h.level("notes0", "embed")
		h.level("notes1", "struct")
		lv, err := h.ws.Levels(ctx)
		require.NoError(t, err)
		assert.Equal(t, "ents", lv.Of("text/tg.md"))
		assert.Equal(t, "embed", lv.Of("notes0/n1.md"))
		assert.Equal(t, "struct", lv.Of("notes1/n1.md"))
		h.level("notes0", "")
		lv, _ = h.ws.Levels(ctx)
		assert.Equal(t, "ents", lv.Of("notes0/n1.md"))
		assert.Error(t, h.ws.UpdateAttrs(ctx, "notes0", knowledge.Attrs{Level: "dense"}))
		evs, err := h.ws.Events(ctx, catalog.EventFilter{Op: "level"})
		require.NoError(t, err)
		assert.Len(t, evs, 4)
	})
}

func TestIsTextFile(t *testing.T) {
	st := newStore(t)
	write(t, st, "note.txt", "a note a person wrote\n")
	write(t, st, "empty.txt", "")
	write(t, st, "logo.bin", "GIF89a\x00\x01binary")
	write(t, st, "big.csv", strings.Repeat("x", maxTextFile+1))
	write(t, st, "limit.csv", strings.Repeat("x", maxTextFile))
	write(t, st, "sub/x.txt", "x")
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"a text file is text", "note.txt", true},
		{"a file of exactly the limit is text", "limit.csv", true},
		{"an empty file is not", "empty.txt", false},
		{"a NUL byte in the head makes a binary", "logo.bin", false},
		{"a file above the limit is data", "big.csv", false},
		{"a missing file is not", "missing.txt", false},
		{"a folder is not", "sub", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, isTextFile(ctx, st, c.path))
		})
	}
}
