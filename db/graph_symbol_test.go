package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const symbolFixtureSource = `package s

func Top() {
	Mid()
	Leaf()
}

func Mid() {
	Leaf()
}

func Leaf() {}

func Alone() {}
`

func symbolFixture(t *testing.T) (*DB, string) {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("s.go", []byte(symbolFixtureSource), 0644))
	require.NoError(t, os.WriteFile("caller.go", []byte("package s\n\nfunc Outside() {\n\tMid()\n}\n"), 0644))
	database := cwdDB(t, "")
	require.NoError(t, database.parseFile(t.Context(), "s.go"))
	require.NoError(t, database.parseFile(t.Context(), "caller.go"))
	return database, "s.go"
}

func nodeIDs(g gwmodel.Graph) []string {
	var ids []string
	for _, n := range g.Nodes {
		ids = append(ids, n.ID)
	}
	return ids
}

func edgePairs(g gwmodel.Graph) []string {
	var pairs []string
	for _, e := range g.Edges {
		pairs = append(pairs, e.From+"->"+e.To)
	}
	return pairs
}

func TestWeightFromLines(t *testing.T) {
	tests := []struct {
		name       string
		start, end int
		want       int
	}{
		{"MultiLine", 3, 7, 5},
		{"SingleLine", 4, 4, 1},
		{"EndBeforeStartFallsBackToOne", 9, 3, 1},
		{"ZeroLinesFallBackToOne", 0, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, weightFromLines(tt.start, tt.end))
		})
	}
}

func TestSymbolWeight(t *testing.T) {
	t.Run("the line span, at least one", func(t *testing.T) {
		assert.Equal(t, 5, symbolWeight(&model.Node{Line: 3, EndLine: 7}))
		assert.Equal(t, 1, symbolWeight(&model.Node{Line: 3, EndLine: 3}))
		assert.Equal(t, 1, symbolWeight(&model.Node{}))
	})
}

func TestDB_symbolGraph(t *testing.T) {
	database, file := symbolFixture(t)

	t.Run("BareFileGivesTheFileGraph", func(t *testing.T) {
		g, err := database.symbolGraph(t.Context(), file)
		require.NoError(t, err)
		assert.Equal(t, file, g.Attributes[model.AttrRoot])
		assert.Contains(t, nodeIDs(g), file+":Top")
	})
	t.Run("FileColonNameGivesTheNeighbourhood", func(t *testing.T) {
		g, err := database.symbolGraph(t.Context(), file+":Mid")
		require.NoError(t, err)
		assert.Equal(t, file+":Mid", g.Attributes[model.AttrRoot])
	})
	t.Run("UnknownSymbolIsAnError", func(t *testing.T) {
		_, err := database.symbolGraph(t.Context(), file+":Nope")
		assert.Error(t, err)
	})
}

func TestDB_fileSymbolGraph(t *testing.T) {
	database, file := symbolFixture(t)

	t.Run("ListsEverySymbolOfTheFileSorted", func(t *testing.T) {
		g, err := database.fileSymbolGraph(t.Context(), file)
		require.NoError(t, err)
		assert.Equal(t, []string{file + ":Alone", file + ":Leaf", file + ":Mid", file + ":Top"}, nodeIDs(g))
		assert.Equal(t, "symbol", g.Attributes[model.AttrLevel])
	})
	t.Run("NodesAreSizedByTheirLineCount", func(t *testing.T) {
		g, err := database.fileSymbolGraph(t.Context(), file)
		require.NoError(t, err)
		weights := map[string]int{}
		for _, n := range g.Nodes {
			weights[model.NodeName(n)] = model.NodeWeight(n)
			assert.Equal(t, "func", model.NodeKind(n))
		}
		assert.Equal(t, 4, weights["Top"])
		assert.Equal(t, 1, weights["Leaf"])
	})
	t.Run("OnlyCallsBetweenTheFilesOwnSymbolsAreEdges", func(t *testing.T) {
		g, err := database.fileSymbolGraph(t.Context(), file)
		require.NoError(t, err)
		assert.Equal(t, []string{
			file + ":Mid->" + file + ":Leaf",
			file + ":Top->" + file + ":Leaf",
			file + ":Top->" + file + ":Mid",
		}, edgePairs(g))
		for _, e := range g.Edges {
			assert.False(t, model.EdgeApproximate(e))
			assert.Equal(t, 1, model.EdgeWeight(e))
		}
	})
	t.Run("UnknownFileIsAnEmptyGraph", func(t *testing.T) {
		g, err := database.fileSymbolGraph(t.Context(), "nope.go")
		require.NoError(t, err)
		assert.Empty(t, g.Nodes)
		assert.Empty(t, g.Edges)
	})
}

func TestDB_symbolNeighborhood(t *testing.T) {
	database, file := symbolFixture(t)

	t.Run("CenterThenCallersAndCalleesAcrossFiles", func(t *testing.T) {
		g, err := database.symbolNeighborhood(file, "Mid")
		require.NoError(t, err)
		require.NotEmpty(t, g.Nodes)
		assert.Equal(t, file+":Mid", g.Nodes[0].ID, "the center is always first")
		assert.ElementsMatch(t, []string{file + ":Mid", file + ":Top", "caller.go:Outside", file + ":Leaf"}, nodeIDs(g))
		assert.ElementsMatch(t, []string{
			file + ":Top->" + file + ":Mid",
			"caller.go:Outside->" + file + ":Mid",
			file + ":Mid->" + file + ":Leaf",
		}, edgePairs(g))
		assert.Equal(t, file+":Mid", g.Attributes[model.AttrRoot])
		assert.Equal(t, "symbol", g.Attributes[model.AttrLevel])
	})
	t.Run("NeighboursAreSortedAfterTheCenter", func(t *testing.T) {
		g, err := database.symbolNeighborhood(file, "Mid")
		require.NoError(t, err)
		assert.IsIncreasing(t, nodeIDs(g)[1:])
	})
	t.Run("ASymbolWithNoCallsIsJustTheCenter", func(t *testing.T) {
		g, err := database.symbolNeighborhood(file, "Alone")
		require.NoError(t, err)
		assert.Equal(t, []string{file + ":Alone"}, nodeIDs(g))
		assert.Empty(t, g.Edges)
	})
	t.Run("CallsToUnindexedFunctionsAreSkipped", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join("ext.go"), []byte("package s\n\nfunc UsesStd() {\n\tprintln(1)\n\tstdlibThing()\n}\n"), 0644))
		require.NoError(t, database.parseFile(t.Context(), "ext.go"))
		g, err := database.symbolNeighborhood("ext.go", "UsesStd")
		require.NoError(t, err)
		assert.Equal(t, []string{"ext.go:UsesStd"}, nodeIDs(g))
	})
	t.Run("UnknownSymbolIsAnError", func(t *testing.T) {
		_, err := database.symbolNeighborhood(file, "Nope")
		assert.ErrorContains(t, err, "not found")
	})
	t.Run("WrongFileIsAnError", func(t *testing.T) {
		_, err := database.symbolNeighborhood("caller.go", "Mid")
		assert.Error(t, err)
	})
}
