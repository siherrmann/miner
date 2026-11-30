package retr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokens(t *testing.T) {
	t.Run("an identifier gives its folded word and its parts", func(t *testing.T) {
		assert.Contains(t, Tokens("GPUTopKBatch"), "gputopkbatch")
		assert.Contains(t, Tokens("GPUTopKBatch"), "top")
		assert.Contains(t, Tokens("GPUTopKBatch"), "batch")
	})
	t.Run("a snake case name gives its parts", func(t *testing.T) {
		assert.Contains(t, Tokens("snake_case_name"), "case")
	})
	t.Run("umlauts are spelled out", func(t *testing.T) {
		assert.Equal(t, []string{"kuendigung"}, Tokens("Kündigung"))
	})
	t.Run("punctuation separates words", func(t *testing.T) {
		assert.Equal(t, []string{"a1", "b2"}, Tokens("a1, b2!"))
	})
	t.Run("an empty text has no tokens", func(t *testing.T) {
		assert.Empty(t, Tokens(" ,.; "))
	})
}

// FuzzTokens checks that any text tokenizes without a panic into non-empty tokens.
func FuzzTokens(f *testing.F) {
	for _, s := range []string{"GPUTopKBatch", "snake_case_name", "Kündigung", "§ 433 Abs. 1", "", "\xff\xfe", "C++-Code"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, tok := range Tokens(s) {
			require.NotEmpty(t, tok)
		}
	})
}

func TestSplitWords(t *testing.T) {
	t.Run("cuts at everything but letters, digits, underscores and paragraph signs", func(t *testing.T) {
		assert.Equal(t, []string{"§", "433", "Abs", "1", "snake_case"}, splitWords("§ 433 Abs. 1 (snake_case)"))
	})
	t.Run("a word at the end is kept", func(t *testing.T) {
		assert.Equal(t, []string{"a", "b"}, splitWords("a-b"))
	})
	t.Run("no word gives nothing", func(t *testing.T) {
		assert.Nil(t, splitWords("--- ..."))
	})
}

func TestIdentParts(t *testing.T) {
	t.Run("splits at case changes", func(t *testing.T) {
		assert.Equal(t, []string{"gpu", "top", "batch"}, identParts("GPUTopKBatch"))
	})
	t.Run("splits at underscores", func(t *testing.T) {
		assert.Equal(t, []string{"snake", "case", "name"}, identParts("snake_case_name"))
	})
	t.Run("a digit ends a part before an upper case letter", func(t *testing.T) {
		assert.Equal(t, []string{"conv1", "layer"}, identParts("conv1Layer"))
	})
	t.Run("a plain word has no parts", func(t *testing.T) {
		assert.Nil(t, identParts("Kaufvertrag"))
		assert.Nil(t, identParts("lower"))
	})
}

func TestHasInnerUpper(t *testing.T) {
	t.Run("an upper case letter after the first is inner", func(t *testing.T) {
		assert.True(t, hasInnerUpper("topK"))
	})
	t.Run("a capital first letter is not", func(t *testing.T) {
		assert.False(t, hasInnerUpper("Mieter"))
		assert.False(t, hasInnerUpper(""))
	})
}

// lexData is a small index of three chunks for the BM25 tests: "kauf miete",
// "miete", "kauf kauf pacht".
func lexData() *Data {
	return &Data{
		Chunks:    make([]Chunk, 3),
		Terms:     []string{"kauf", "miete", "pacht"},
		PostOff:   []uint32{0, 2, 4, 5},
		PostChunk: []uint32{0, 2, 0, 1, 2},
		PostTF:    []uint16{1, 2, 1, 1, 1},
		DocLen:    []uint16{2, 1, 3},
	}
}

func TestNewLexical(t *testing.T) {
	l := newLexical(lexData())
	t.Run("averages the chunk lengths", func(t *testing.T) {
		assert.InDelta(t, 2.0, l.avgLen, 1e-9)
	})
	t.Run("indexes every term", func(t *testing.T) {
		assert.Equal(t, map[string]int{"kauf": 0, "miete": 1, "pacht": 2}, l.term)
	})
	t.Run("a rarer term weighs more", func(t *testing.T) {
		assert.Greater(t, l.idf[2], l.idf[0])
	})
	t.Run("an empty index has no length", func(t *testing.T) {
		assert.Zero(t, newLexical(&Data{PostOff: []uint32{0}}).avgLen)
	})
}

func TestLexical_score(t *testing.T) {
	l := newLexical(lexData())
	t.Run("scores the chunks that hold a query term", func(t *testing.T) {
		s := l.score("pacht")
		assert.Len(t, s, 1)
		assert.Greater(t, s[2], float32(0))
	})
	t.Run("a repeated query term counts once", func(t *testing.T) {
		assert.Equal(t, l.score("pacht"), l.score("pacht pacht"))
	})
	t.Run("a term in more than half of the chunks says nothing", func(t *testing.T) {
		assert.Empty(t, l.score("kauf miete"))
	})
	t.Run("an unknown term scores nothing", func(t *testing.T) {
		assert.Empty(t, l.score("leasing"))
	})
}

func TestTop(t *testing.T) {
	m := map[int]float32{3: 1, 1: 2, 2: 1, 0: 0.5}
	t.Run("best first, ties by chunk", func(t *testing.T) {
		assert.Equal(t, []Hit{{1, 2}, {2, 1}, {3, 1}}, top(m, 3))
	})
	t.Run("k larger than the map returns all", func(t *testing.T) {
		assert.Len(t, top(m, 10), 4)
	})
	t.Run("an empty map gives an empty list", func(t *testing.T) {
		assert.Empty(t, top(nil, 3))
	})
}
