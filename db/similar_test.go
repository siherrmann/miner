package db

import (
	"fmt"
	"math"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_SimilarName(t *testing.T) {
	t.Run("OffersNearMissesClosestFirst", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"HandleUserMessage": {{Type: "func", Name: "HandleUserMessage", FilePath: "core/crew/chat.go"}},
			"HandleUser":        {{Type: "func", Name: "HandleUser", FilePath: "core/crew/user.go"}},
			"ParseTurn":         {{Type: "func", Name: "ParseTurn", FilePath: "core/agent/turn.go"}},
			"maxSteps":          {{Type: "variable", Name: "maxSteps", FilePath: "core/agent/run.go"}},
		}}

		got := d.SimilarName("handleusermsg", "", 3)
		require.NotEmpty(t, got)
		assert.Contains(t, []string{"HandleUser", "HandleUserMessage"}, got[0])

		got = d.SimilarName("HandleUsr", "", 5)
		require.NotEmpty(t, got, "a typo should find its name")
		assert.Equal(t, "HandleUser", got[0], "a typo should find its name first")

		assert.Equal(t, []string{"ParseTurn"}, d.SimilarName("ParseTrun", "", 5), "a transposition is within two typos")
		assert.Empty(t, d.SimilarName("maxSteps", "", 5), "variables are not declarations to look up")
		assert.Empty(t, d.SimilarName("Nothing", "", 5), "nothing is close")
	})
	t.Run("no limit (math.MaxInt) lists every close name", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{"Run": {{Type: "func", Name: "Run", FilePath: "a.go"}}}}
		assert.Equal(t, []string{"Run"}, d.SimilarName("run", "", math.MaxInt))
	})
	t.Run("ExactCaseInsensitiveMatchComesFirst", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"Run":    {{Type: "func", Name: "Run", FilePath: "a.go"}},
			"RunAll": {{Type: "func", Name: "RunAll", FilePath: "b.go"}},
		}}
		assert.Equal(t, []string{"Run", "RunAll"}, d.SimilarName("run", "", 5))
	})
	t.Run("SubstringMatchesRankByLengthDifference", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"RunAllTheThings": {{Type: "func", Name: "RunAllTheThings", FilePath: "a.go"}},
			"RunAll":          {{Type: "func", Name: "RunAll", FilePath: "b.go"}},
		}}
		assert.Equal(t, []string{"RunAll", "RunAllTheThings"}, d.SimilarName("Run", "", 5))
	})
	t.Run("LimitCapsTheList", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{}}
		for _, n := range []string{"Run1", "Run2", "Run3", "Run4"} {
			d.nodes[n] = []*model.Node{{Type: "func", Name: n, FilePath: "a.go"}}
		}
		assert.Len(t, d.SimilarName("Run", "", 2), 2)
	})
	t.Run("KindNarrowsTheCandidates", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"Run":    {{Type: "func", Name: "Run", FilePath: "a.go"}},
			"Runner": {{Type: "type", Name: "Runner", FilePath: "a.go"}},
		}}
		assert.Equal(t, []string{"Runner"}, d.SimilarName("run", "type", 5))
	})
	t.Run("NamesDefinedInSeveralFilesAreListedOnce", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"Helper": {{Type: "func", Name: "Helper", FilePath: "z.go"}, {Type: "func", Name: "Helper", FilePath: "a.go"}},
		}}
		assert.Equal(t, []string{"Helper"}, d.SimilarName("helper", "", 3))
	})
	t.Run("ImportsAreNotCandidates", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{
			"fmt": {{Type: "import", Name: "fmt", FilePath: "a.go"}},
		}}
		assert.Empty(t, d.SimilarName("fmt", "", 3))
	})
	t.Run("BlankNameOrNonPositiveLimitGivesNothing", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{"Run": {{Type: "func", Name: "Run", FilePath: "a.go"}}}}
		assert.Nil(t, d.SimilarName("   ", "", 3))
		assert.Nil(t, d.SimilarName("Run", "", 0))
		assert.Nil(t, d.SimilarName("Run", "", -1))
	})
	t.Run("NameIsTrimmed", func(t *testing.T) {
		d := &DB{nodes: map[string][]*model.Node{"Run": {{Type: "func", Name: "Run", FilePath: "a.go"}}}}
		assert.Equal(t, []string{"Run"}, d.SimilarName("  Run \n", "", 3))
	})
}

func TestAbs(t *testing.T) {
	tests := []struct{ in, want int }{{5, 5}, {-5, 5}, {0, 0}, {-1, 1}}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.in), func(t *testing.T) {
			assert.Equal(t, tt.want, abs(tt.in))
		})
	}
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want int
	}{
		{"Identical", "kitten", "kitten", 0},
		{"BothEmpty", "", "", 0},
		{"EmptyToWord", "", "abc", 3},
		{"WordToEmpty", "abc", "", 3},
		{"Substitution", "cat", "cut", 1},
		{"Insertion", "cat", "cart", 1},
		{"Deletion", "cart", "cat", 1},
		{"Classic", "kitten", "sitting", 3},
		{"Transposition", "ab", "ba", 2},
		{"MultiByteRunesCountOnce", "müde", "mude", 1},
		{"CaseMatters", "A", "a", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, editDistance(tt.a, tt.b))
			assert.Equal(t, tt.want, editDistance(tt.b, tt.a), "symmetric")
		})
	}
}
