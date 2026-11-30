package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestMiner_Search(t *testing.T) {
	m := embedded(t)
	t.Run("each mode answers in its fields", func(t *testing.T) {
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchFile, Query: ".md"})
		require.NoError(t, err)
		assert.Equal(t, model.SearchFile, got.Mode)
		assert.NotEmpty(t, got.Files)
	})
	t.Run("an unknown mode is invalid", func(t *testing.T) {
		_, err := m.Search(t.Context(), &model.Search{Mode: "sense", Query: "x"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a search without a query is invalid", func(t *testing.T) {
		_, err := m.Search(t.Context(), &model.Search{Mode: model.SearchCode})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_searchMeaning(t *testing.T) {
	m := embedded(t)
	t.Run("BM25 alone without a vector", func(t *testing.T) {
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchMeaning, Query: "Miete Werktag", K: 1})
		require.NoError(t, err)
		require.Len(t, got.Hits, 1)
		assert.False(t, got.Dense)
		assert.Equal(t, "docs/a.md", got.Hits[0].Path)
		assert.Contains(t, got.Hits[0].Text, "Miete")
	})
}

func TestMiner_searchCode(t *testing.T) {
	m := project(t)
	t.Run("the matching lines, with the total before the limit", func(t *testing.T) {
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchCode, Query: "func", Limit: 1})
		require.NoError(t, err)
		assert.Len(t, got.Lines, 1)
		assert.Greater(t, got.Total, 1)
	})
	t.Run("context lines come with a match", func(t *testing.T) {
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchCode, Query: "x := 1", Context: 1})
		require.NoError(t, err)
		require.Len(t, got.Lines, 1)
		assert.Equal(t, model.LineHit{Path: "lib/lib.go", Line: 5, Text: "x := 1", Before: []string{"func Helper() int {"}, After: []string{"\treturn x"}}, got.Lines[0])
	})
}

func TestMiner_searchFile(t *testing.T) {
	m := project(t)
	t.Run("files by extension, relative to the root", func(t *testing.T) {
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchFile, Query: ".go", Root: "lib"})
		require.NoError(t, err)
		assert.Equal(t, []model.Entry{{Path: "lib.go", Size: int64(len(projectFiles["lib/lib.go"]))}}, got.Files)
	})
	t.Run("an empty pattern is an error", func(t *testing.T) {
		_, err := m.searchFile(t.Context(), &model.Search{Mode: model.SearchFile, Query: " "})
		assert.Error(t, err)
	})
}

func TestMiner_searchRows(t *testing.T) {
	t.Run("the atoms closest to the question, best first", func(t *testing.T) {
		m := topics(t)
		handRows(t, m)
		_, err := m.Index(t.Context(), &model.Index{}, nil)
		require.NoError(t, err)
		got, err := m.Search(t.Context(), &model.Search{Mode: model.SearchRows, Tokens: []int32{1, 2}, Rows: append(topicRow(1), topicRow(1)...), K: 2})
		require.NoError(t, err)
		require.Len(t, got.Hits, 2)
		assert.Contains(t, got.Hits[0].Text, "Topic 1")
		assert.Equal(t, 1, got.Hits[0].Rank)
		assert.Equal(t, rowSig, got.Sig)
	})
	t.Run("nothing configured is not found", func(t *testing.T) {
		_, err := open(t, newStore(t)).Search(t.Context(), &model.Search{Mode: model.SearchRows, Tokens: []int32{1}, Rows: []float32{1}})
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestKOf(t *testing.T) {
	t.Run("the k asked for", func(t *testing.T) {
		assert.Equal(t, 3, kOf(&model.Search{K: 3}))
	})
	t.Run("ten by default", func(t *testing.T) {
		assert.Equal(t, defaultK, kOf(&model.Search{}))
	})
}

func TestLimited(t *testing.T) {
	t.Run("cuts to the limit", func(t *testing.T) {
		assert.Equal(t, []int{1, 2}, limited([]int{1, 2, 3}, 2))
	})
	t.Run("no limit keeps everything", func(t *testing.T) {
		assert.Equal(t, []int{1, 2, 3}, limited([]int{1, 2, 3}, 0))
	})
}

func TestMiner_Replace(t *testing.T) {
	m := project(t)
	t.Run("replaces the text and counts the places", func(t *testing.T) {
		r, err := m.Replace(t.Context(), &model.Replace{Search: "# demo", With: "# Demo"})
		require.NoError(t, err)
		assert.Equal(t, 1, r.Count)
		assert.Equal(t, "# Demo\n", read(t, m, "README.md"))
	})
	t.Run("no search text is invalid", func(t *testing.T) {
		_, err := m.Replace(t.Context(), &model.Replace{With: "x"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}
