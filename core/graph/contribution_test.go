package graph

import (
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContribute(t *testing.T) {
	ms := catalog.MentionSet{Mentions: []catalog.Mention{
		{Window: 1, Key: "c:a", Raw: "A", Typ: "person", Score: 0.5, Origin: catalog.OriginModel},
		{Window: 1, Key: "c:a", Raw: "A2", Typ: "place", Score: 0.9, Origin: catalog.OriginModel},
		{Window: 1, Key: "c:b", Raw: "B", Score: 0.4, Origin: catalog.OriginModel},
		{Window: 2, Key: "c:alias", Raw: "Al", Score: 0.7, Origin: catalog.OriginModel},
		{Window: 2, Key: "c:b", Raw: "B", Score: 0.6, Origin: catalog.OriginModel},
		{Window: -1, Key: "sec:h", Raw: "H", Typ: "heading", Origin: catalog.OriginGrammar},
		{Window: -1, Key: "sec:h", Raw: "H", Typ: "heading", Origin: catalog.OriginGrammar},
	}}
	al := ents.Aliases{"c:alias": "c:a"}

	t.Run("a key counts once per window with its best score and the type of the best mention", func(t *testing.T) {
		c := contribute(ms, al, 0)
		require.Contains(t, c.Ents, "c:a")
		a := c.Ents["c:a"]
		assert.Equal(t, 2, a.Atoms, "windows 1 and 2, the alias folded in")
		assert.Equal(t, 1, a.Blobs)
		assert.InDelta(t, 0.9+0.7, a.Score, 1e-6)
		assert.Equal(t, map[string]int{"place": 1}, a.Types)
		assert.Equal(t, "A", a.Name, "the first spelling names it")
	})
	t.Run("a mention without window is a window of its own", func(t *testing.T) {
		c := contribute(ms, al, 0)
		assert.Equal(t, 4, c.Windows)
		assert.Equal(t, 2, c.Ents["sec:h"].Atoms)
		assert.Equal(t, 2, c.Ents["sec:h"].Grammar)
	})
	t.Run("the keys of a window are pairs, counted per window", func(t *testing.T) {
		c := contribute(ms, al, 0)
		assert.Equal(t, map[[2]string]pairAcc{{"c:a", "c:b"}: {Windows: 2, Blobs: 1}}, c.Pairs)
	})
	t.Run("the cap keeps the best scoring keys of a window", func(t *testing.T) {
		three := catalog.MentionSet{Mentions: []catalog.Mention{
			{Window: 0, Key: "c:x", Score: 0.1}, {Window: 0, Key: "c:y", Score: 0.9}, {Window: 0, Key: "c:z", Score: 0.8},
		}}
		c := contribute(three, nil, 2)
		assert.Equal(t, map[[2]string]pairAcc{{"c:y", "c:z"}: {Windows: 1, Blobs: 1}}, c.Pairs)
		assert.Len(t, c.Ents, 3, "every key is still counted")
	})
	t.Run("an empty set adds nothing", func(t *testing.T) {
		c := contribute(catalog.MentionSet{}, nil, 0)
		assert.Empty(t, c.Ents)
		assert.Empty(t, c.Pairs)
		assert.Zero(t, c.Windows)
	})
}

func TestEntAcc_zero(t *testing.T) {
	t.Run("no change at all", func(t *testing.T) {
		assert.True(t, (&entAcc{Score: 1e-12, Types: map[string]int{"a": 0}}).zero())
	})
	for name, a := range map[string]*entAcc{
		"atoms changed":   {Atoms: 1},
		"blobs changed":   {Blobs: -1},
		"grammar changed": {Grammar: 1},
		"score changed":   {Score: -0.5},
		"a type changed":  {Types: map[string]int{"a": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.False(t, a.zero())
		})
	}
}
