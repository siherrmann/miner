package graph

import (
	"context"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/feed"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ruleModel finds four fixed words of a statute, each with its own label.
type ruleModel struct{}

func (ruleModel) Sig() string { return "rule-fake" }

func (ruleModel) Extract(_ context.Context, texts []string) ([][]ents.Span, error) {
	out := make([][]ents.Span, len(texts))
	for i, t := range texts {
		for _, c := range []struct{ w, l string }{{"Absatz 1 Satz 2", "law or legal norm"}, {"Glaeubiger", "person"}, {"Kuendigung", "legal concept"}, {"Vorschriften", "law or legal norm"}} {
			if k := strings.Index(t, c.w); k >= 0 {
				out[i] = append(out[i], ents.Span{Start: k, End: k + len(c.w), Label: c.l, Score: 0.9})
			}
		}
	}
	return out, nil
}

func TestPublisher_version(t *testing.T) {
	t.Run("the atomizer and the model", func(t *testing.T) {
		assert.Equal(t, ents.Version+"|rule-fake", (&Publisher{Sig: "rule-fake"}).version(), "there is no rule signature")
	})
	t.Run("without a model the grammar only", func(t *testing.T) {
		assert.Equal(t, ents.Version+"|none", (&Publisher{}).version())
	})
}

func TestPublisher_cachePrefix(t *testing.T) {
	t.Run("is the feed's prefix of the signature", func(t *testing.T) {
		assert.Equal(t, feed.CachePrefix("m1"), (&Publisher{Sig: "m1"}).cachePrefix())
		assert.NotEqual(t, (&Publisher{Sig: "m1"}).cachePrefix(), (&Publisher{Sig: "m2"}).cachePrefix())
	})
}

func TestPublisher_Has(t *testing.T) {
	ws, eng := newWS(t)
	text := topicDoc(0, 0, 4)
	put(t, ws, "a.md", text)
	build(t, ws, eng, nil)
	h := blob.Sum([]byte(text))
	t.Run("a set of this version", func(t *testing.T) {
		assert.True(t, (&Publisher{WS: ws}).Has(ctx, ws.RootID, h))
	})
	t.Run("a set of another version is not this publisher's", func(t *testing.T) {
		assert.False(t, (&Publisher{WS: ws, Sig: "m"}).Has(ctx, ws.RootID, h))
	})
	t.Run("a blob without a set", func(t *testing.T) {
		assert.False(t, (&Publisher{WS: ws}).Has(ctx, ws.RootID, "none"))
	})
}

func TestPublisher_PublishEntities(t *testing.T) {
	t.Run("nothing to publish is no work", func(t *testing.T) {
		ws, _ := newWS(t)
		p := &Publisher{WS: ws}
		require.NoError(t, p.PublishEntities(ctx, ws.RootID, nil))
		assert.Equal(t, PubStats{}, p.Stats)
	})

	t.Run("the atom cache answers the unchanged atoms of a new version", func(t *testing.T) {
		files := corpus(2, 4, 8)
		ws, eng := newWS(t)
		putAll(t, ws, files)
		m := &fakeModel{}
		rep := build(t, ws, eng, m)
		assert.Greater(t, rep.Pub.OpenAtoms, 0)
		assert.Equal(t, rep.Pub.UniqueAtoms, rep.Pub.OpenAtoms+rep.Pub.CacheHits)

		old := files["t0/d00.md"]
		changed := strings.Replace(old, "handelt von", "berichtet ueber", 1)
		require.NotEqual(t, old, changed)
		put(t, ws, "t0/d00.md", changed)
		before := m.texts
		rep = build(t, ws, eng, m)
		assert.Equal(t, 1, rep.Derived)
		asked := m.texts - before
		assert.Greater(t, rep.Pub.UniqueAtoms, asked, "unchanged atoms come from the cache")
		assert.Less(t, asked, 3)
		assert.Equal(t, rep.Pub.UniqueAtoms, rep.Pub.CacheHits+rep.Pub.OpenAtoms)

		rep = build(t, ws, eng, nil)
		assert.Equal(t, 8, rep.Derived, "level lowered to struct: every document is re-derived from its stored set")
		assert.Equal(t, 8, rep.Completed, "no parse: the stored grammar entities and atoms are enough")
		assert.Equal(t, 0, rep.Know.Docs)
		assert.Equal(t, 8, rep.Lowered)
		assert.Greater(t, rep.AtomsDropped, 0, "the model's cache rows go with the level")
		assert.True(t, rep.Sync.Full)
		assert.Equal(t, "density level or pipeline version of a blob changed", rep.Sync.Reason)
		for k := range snapshot(t, ws).Ents {
			assert.False(t, strings.HasPrefix(k, "c:"), "no model entities without a model: %s", k)
		}
	})

	t.Run("a set with atoms the cache cannot answer is open", func(t *testing.T) {
		ws, eng := newWS(t)
		text := topicDoc(0, 0, 4)
		put(t, ws, "a.md", text)
		require.NoError(t, feed.UpdateEntity(ctx, ws, "fake-v1"))
		_, err := Build(ctx, ws, Options{Engine: eng, Level: func(string) string { return catalog.LevelEnts }})
		require.NoError(t, err)
		ms := mentions(t, ws, text)
		assert.True(t, strings.HasSuffix(ms.Version, openSuffix), ms.Version)
		assert.False(t, (&Publisher{WS: ws, Sig: "fake-v1"}).Has(ctx, ws.RootID, blob.Sum([]byte(text))), "an open set is never current")
	})

	t.Run("grammar keys and model spans round trip to the text", func(t *testing.T) {
		ws, eng := newWS(t)
		text := "---\nTitle: Testgesetz\njurabk: TG\n---\n\n# Testgesetz\n\n##### § 1 Erstes\n\n(1) Siehe § 2 Abs. 1 und § 3. Der Mieter Karl Schmidt zahlt Miete.\n\n##### § 2 Zweites\n\nText.\n"
		put(t, ws, "tg.md", text)
		build(t, ws, eng, &fakeModel{})
		ms := mentions(t, ws, text)
		require.NotEmpty(t, ms.Mentions)
		keys := map[string]bool{}
		for _, mn := range ms.Mentions {
			keys[mn.Key] = true
			assert.Contains(t, strings.TrimSpace(ents.ViewOf(text[mn.Start:mn.End])), strings.TrimSpace(mn.Raw), "the span of %s holds the raw text", mn.Key)
			if mn.Origin == catalog.OriginModel {
				assert.NotEmpty(t, mn.Typ)
				assert.Greater(t, mn.Score, float32(0.4))
			}
		}
		assert.True(t, keys["sec:testgesetz"], "the title heading: %v", keys)
		assert.True(t, keys["sec:testgesetz > § 1 erstes"], "a heading with a paragraph sign is a heading like any other: %v", keys)
		assert.True(t, keys["sec:testgesetz > § 2 zweites"], "%v", keys)
		for k := range keys {
			assert.False(t, strings.HasPrefix(k, "norm:"), "there are no norm entities: %s", k)
		}
		assert.True(t, keys["c:karl schmidt"] || keys["c:mieter"] || keys["c:miete"], "model entities: %v", keys)
	})
}

func TestPublisher_modelMentions(t *testing.T) {
	view := "Der Mieter zahlt die Kündigung 12 mal"
	doc := ents.Doc{
		Atoms:   []ents.Atom{{K: 0, Start: 100, End: 100 + len(view), View: view, Hash: "h", Window: 7}},
		Grammar: []catalog.Mention{{Atom: 0, Start: 104, End: 110, Key: "sec:mieter"}},
	}
	mention := func(spans ...ents.Span) ([]catalog.Mention, PubStats) {
		p := &Publisher{Sig: "m"}
		out := p.modelMentions(doc, map[string][]feed.Span{"h": spans})
		return out, p.Stats
	}

	t.Run("a span becomes a mention at the blob offset with the folded key", func(t *testing.T) {
		k := strings.Index(view, "Kündigung")
		out, st := mention(ents.Span{Start: k - 1, End: k + len("Kündigung") + 1, Label: "Legal Concept", Score: 0.8})
		require.Len(t, out, 1)
		assert.Equal(t, catalog.Mention{Atom: 0, Window: 7, Start: 100 + k, End: 100 + k + len("Kündigung"), Key: "c:kuendigung",
			Raw: "Kündigung", Typ: "legal concept", Score: 0.8, Origin: catalog.OriginModel}, out[0], "the blanks around it are trimmed")
		assert.Equal(t, PubStats{ModelSpans: 1}, st)
	})
	t.Run("a span over a grammar mention is dropped", func(t *testing.T) {
		out, st := mention(ents.Span{Start: 4, End: 10, Label: "person", Score: 0.9})
		assert.Empty(t, out)
		assert.Equal(t, 1, st.Dropped)
	})
	t.Run("a span without a key is dropped", func(t *testing.T) {
		k := strings.Index(view, "12")
		out, st := mention(ents.Span{Start: k, End: k + 2, Label: "number", Score: 0.9})
		assert.Empty(t, out)
		assert.Equal(t, 1, st.Dropped)
	})
	t.Run("a span outside the view or inside a rune is dropped", func(t *testing.T) {
		k := strings.Index(view, "ü")
		out, st := mention(ents.Span{Start: -1, End: 3}, ents.Span{Start: 0, End: len(view) + 1}, ents.Span{Start: 5, End: 5}, ents.Span{Start: k + 1, End: k + 5})
		assert.Empty(t, out)
		assert.Equal(t, PubStats{ModelSpans: 4, Dropped: 4}, st)
	})
	t.Run("no rule judges what the model found", func(t *testing.T) {
		ws, eng := newWS(t)
		put(t, ws, "g.md", "---\nTitle: Testgesetz\njurabk: TG\n---\n\n# Buch 1\n\n## § 1 Kauf\n\n(1) Nach Absatz 1 Satz 2 muss der Glaeubiger die Kuendigung erklaeren und die Vorschriften beachten, die hier gelten.\n")
		rep := build(t, ws, eng, ruleModel{})
		assert.Equal(t, 0, rep.Pub.Dropped)
		var keys []string
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			rows, err := tx.ScanRows(ws.RootID, catalog.TableEntity, catalog.RowFilter{Prefix: "c:"})
			require.NoError(t, err)
			for _, r := range rows {
				e, err := catalog.GetEntity(tx, ws.RootID, r.Key)
				require.NoError(t, err)
				keys = append(keys, e.Key+"/"+e.Typ)
			}
			return nil
		}))
		assert.ElementsMatch(t, []string{"c:absatz 1 satz 2/law or legal norm", "c:glaeubiger/person", "c:kuendigung/legal concept", "c:vorschriften/law or legal norm"}, keys)
	})
}
