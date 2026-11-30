package db

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	gwmodel "github.com/siherrmann/graphWriter/model"
	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_GetGraph(t *testing.T) {
	t.Run("CarriesDescriptions", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core", "Core.", DescriptorOptions{})
		require.NoError(t, err)

		g, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)
		found := false
		for _, n := range g.Nodes {
			if n.ID == "core" {
				found = true
				assert.Equal(t, "Core.", n.Description)
				assert.Equal(t, model.StatusOK, n.Attributes[model.AttrStatus])
			}
		}
		assert.True(t, found)
	})
	t.Run("DirLevel", func(t *testing.T) {
		database := setupGraphFixture(t)

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)
		assert.Equal(t, ".", scope.Attributes[model.AttrRoot])
		assert.Equal(t, "dir", scope.Attributes[model.AttrLevel])

		var ids []string
		for _, n := range scope.Nodes {
			ids = append(ids, n.ID)
		}
		assert.ElementsMatch(t, []string{"cmd", "internal", "pkgx", "pkgy"}, ids)

		byPair := make(map[[2]string]gwmodel.Edge, len(scope.Edges))
		for _, e := range scope.Edges {
			byPair[[2]string{e.From, e.To}] = e
		}

		// util.Helper() is a qualified call resolved through cmd/app.go's own
		// import of example.com/proj/internal/util -- exact, not Approximate.
		util, ok := byPair[[2]string{"cmd", "internal"}]
		require.True(t, ok, "expected an exact cmd -> internal edge from util.Helper()")
		assert.False(t, model.EdgeApproximate(util))
		assert.Equal(t, 1, model.EdgeWeight(util))

		// fmt.Println is external (stdlib) -- must not appear as an edge to
		// anything at all, since nothing under root resolves it.
		for pair := range byPair {
			assert.NotEqual(t, "fmt", pair[1], "an external import must never appear as a graph edge target")
		}

		// Stray() is bare and genuinely ambiguous (defined in both pkgx and
		// pkgy, imported by neither) -- rule 4's fallback should spread it
		// across both candidates, each flagged Approximate.
		toX, ok := byPair[[2]string{"cmd", "pkgx"}]
		require.True(t, ok)
		assert.True(t, model.EdgeApproximate(toX))
		toY, ok := byPair[[2]string{"cmd", "pkgy"}]
		require.True(t, ok)
		assert.True(t, model.EdgeApproximate(toY))
	})
	t.Run("FileLevel", func(t *testing.T) {
		database := setupGraphFixture(t)

		scope, err := database.GetGraph(t.Context(), filepath.Join("internal", "util"), "file")
		require.NoError(t, err)
		assert.Equal(t, "file", scope.Attributes[model.AttrLevel])

		byID := make(map[string]gwmodel.Node, len(scope.Nodes))
		for _, n := range scope.Nodes {
			byID[n.ID] = n
		}

		util, ok := byID[filepath.ToSlash(filepath.Join("internal", "util", "util.go"))] // graph IDs are slash paths on every platform
		require.True(t, ok, "expected util.go as a real child of internal/util")
		assert.False(t, model.NodeExternal(util))
		assert.Equal(t, "util.go", model.NodeName(util))
		assert.Equal(t, 2, model.NodeWeight(util), "Helper and Format are util.go's two top-level symbols")

		// cmd/app.go calls util.Helper() -- a real edge crossing internal/util's
		// own boundary from outside it, so cmd shows up as an External node
		// (see graph_boundary.go) even though it isn't one of internal/util's
		// own children.
		cmd, ok := byID["cmd"]
		require.True(t, ok, "expected cmd as an External boundary node (it calls util.Helper())")
		assert.True(t, model.NodeExternal(cmd))
	})
	t.Run("UnknownLevel", func(t *testing.T) {
		database := setupGraphFixture(t)
		_, err := database.GetGraph(t.Context(), ".", "package")
		assert.Error(t, err)
	})
	t.Run("SymbolLevel_File", func(t *testing.T) {
		database := setupGraphFixture(t)

		scope, err := database.GetGraph(t.Context(), filepath.Join("cmd", "app.go"), "symbol")
		require.NoError(t, err)
		assert.Equal(t, "symbol", scope.Attributes[model.AttrLevel])
		require.Len(t, scope.Nodes, 1, "run is app.go's only top-level symbol")
		assert.Equal(t, filepath.Join("cmd", "app.go")+":run", scope.Nodes[0].ID)
		assert.Empty(t, scope.Edges, "run doesn't call any other symbol declared in app.go itself")
	})
	t.Run("SymbolLevel_Neighborhood", func(t *testing.T) {
		database := setupGraphFixture(t)

		ref := filepath.Join("internal", "util", "util.go") + ":Helper"
		scope, err := database.GetGraph(t.Context(), ref, "symbol")
		require.NoError(t, err)
		assert.Equal(t, ref, scope.Attributes[model.AttrRoot])

		var names []string
		for _, n := range scope.Nodes {
			names = append(names, model.NodeName(n))
		}
		assert.Contains(t, names, "Helper")
		assert.Contains(t, names, "run", "run is Helper's only caller")

		require.Len(t, scope.Edges, 1)
		assert.Equal(t, filepath.Join("cmd", "app.go")+":run", scope.Edges[0].From)
		assert.Equal(t, ref, scope.Edges[0].To)
	})
	// TestGraph_DirLevel_AmbiguousSourceDoesNotForceApproximate is a regression
	// test for a real bug found generating an architecture flow for an actual
	// interface-heavy codebase (several backend types each implementing their
	// own same-named "Run" method to satisfy one interface): graphEdges used
	// to flag an edge Approximate whenever its *calling* function's bare name
	// had more than one definition anywhere, even when the *target* had
	// resolved exactly -- so a codebase whose common pattern is "many types
	// share method names" got most of its otherwise-exact edges mislabeled.
	// Measured on the real project: roughly a quarter of all edges were
	// exactly resolved but still force-flagged Approximate this way.
	t.Run("DirLevel_AmbiguousSourceDoesNotForceApproximate", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile("go.mod", []byte("module example.com/ambig\n\ngo 1.22\n"), 0644))
		require.NoError(t, os.MkdirAll(filepath.Join("cpu"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("other"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("engine"), 0755))

		// engine.Init and other.Init both exist -- Init is genuinely ambiguous
		// as a bare name, exactly the "several types share a method name"
		// shape a real interface-heavy codebase has everywhere -- but
		// engine.Init's own call, cpu.Run(), is fully qualified and resolves
		// exactly regardless of that. engine.go is parsed first, so
		// sourceFileFor("Init")'s arbitrary pick among the two Inits still
		// lands on the right one here -- this test is about the Approximate
		// flag no longer being forced by Init's ambiguity at all, not about
		// getting lucky on which file gets picked.
		engineSrc := `package engine

import "example.com/ambig/cpu"

func Init() {
	cpu.Run()
}
`
		require.NoError(t, os.WriteFile(filepath.Join("engine", "engine.go"), []byte(engineSrc), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("cpu", "driver.go"), []byte("package cpu\n\nfunc Run() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("other", "other.go"), []byte("package other\n\nfunc Init() {}\n"), 0644))

		database := cwdDB(t, "")
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("engine", "engine.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("cpu", "driver.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("other", "other.go")))

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)

		var edge *gwmodel.Edge
		for i, e := range scope.Edges {
			if e.From == "engine" && e.To == "cpu" {
				edge = &scope.Edges[i]
			}
		}
		require.NotNil(t, edge, "expected an engine -> cpu edge from cpu.Run()")
		assert.False(t, model.EdgeApproximate(*edge), "the call target (cpu.Run) resolved exactly via the qualified import -- Init being ambiguous (other.Init also exists) must not override that")
	})
	// TestGraph_DirLevel_AmbiguousFallbackDoesNotDoubleCountSameOwner is a
	// regression test for a real bug found on the same real codebase as the
	// source-ambiguity fix above: several backends (cpu, mock, cuda -- all
	// under one "platform" directory) each implementing their own same-named
	// method (Free) is exactly what "several types satisfy one interface"
	// looks like on disk, and Rule 5's fallback used to add one weight unit
	// *per implementation* it found -- so a single ambiguous engine.Cleanup ->
	// Free() call site reported as weight 3 here (one per backend), when only
	// one call actually happened. Weight should count call sites resolved to
	// a destination, not destinations found per call site.
	t.Run("DirLevel_AmbiguousFallbackDoesNotDoubleCountSameOwner", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile("go.mod", []byte("module example.com/fanout\n\ngo 1.22\n"), 0644))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cpu"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "mock"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cuda"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("engine"), 0755))

		// Cleanup's own bare "Free()" call is unqualified (a receiver call in
		// real code, simplified here to a bare call -- Rule 3 doesn't apply
		// either way) and Free is defined once per backend, all under platform.
		require.NoError(t, os.WriteFile(filepath.Join("engine", "engine.go"), []byte("package engine\n\nfunc Cleanup() {\n\tFree()\n}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cpu", "cpu.go"), []byte("package cpu\n\nfunc Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "mock", "mock.go"), []byte("package mock\n\nfunc Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cuda", "cuda.go"), []byte("package cuda\n\nfunc Free() {}\n"), 0644))

		database := cwdDB(t, "")
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("engine", "engine.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cpu", "cpu.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "mock", "mock.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cuda", "cuda.go")))

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)

		var edge *gwmodel.Edge
		for i, e := range scope.Edges {
			if e.From == "engine" && e.To == "platform" {
				edge = &scope.Edges[i]
			}
		}
		require.NotNil(t, edge, "expected an engine -> platform edge from the ambiguous Free() call")
		assert.True(t, model.EdgeApproximate(*edge), "Free is genuinely ambiguous across 3 backends -- this should still be flagged")
		assert.Equal(t, 1, model.EdgeWeight(*edge), "one call site, three same-owner candidates -- weight must be 1, not 3")
	})
	// TestGraph_DirLevel_BoundaryShowsExternalCaller is a regression test for
	// exactly what a real user asked after seeing engine -> platform collapsed
	// into one edge: "shouldn't we still be able to see multiple connections
	// from the caller to the different backends (metal, cuda, rocm, ...)
	// separately?" -- yes, once you zoom into platform itself. Reuses the same
	// three-backend fixture as the fallback-dedup test above, but queries
	// platform's own scope instead of root: engine should show up as an
	// External node (it isn't one of platform's own children) with a separate
	// edge to each backend Free ambiguously might mean, not silently absent.
	t.Run("DirLevel_BoundaryShowsExternalCaller", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile("go.mod", []byte("module example.com/boundary\n\ngo 1.22\n"), 0644))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cpu"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "mock"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cuda"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("engine"), 0755))

		require.NoError(t, os.WriteFile(filepath.Join("engine", "engine.go"), []byte("package engine\n\nfunc Cleanup() {\n\tFree()\n}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cpu", "cpu.go"), []byte("package cpu\n\nfunc Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "mock", "mock.go"), []byte("package mock\n\nfunc Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cuda", "cuda.go"), []byte("package cuda\n\nfunc Free() {}\n"), 0644))

		database := cwdDB(t, "")
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("engine", "engine.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cpu", "cpu.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "mock", "mock.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cuda", "cuda.go")))

		scope, err := database.GetGraph(t.Context(), "platform", "dir")
		require.NoError(t, err)

		var engineNode *gwmodel.Node
		for i, n := range scope.Nodes {
			if n.ID == "engine" {
				engineNode = &scope.Nodes[i]
			}
		}
		require.NotNil(t, engineNode, "expected engine as a boundary node even though it isn't platform's own child")
		assert.True(t, model.NodeExternal(*engineNode))

		targets := make(map[string]gwmodel.Edge)
		for _, e := range scope.Edges {
			if e.From == "engine" {
				targets[e.To] = e
			}
		}
		for _, backend := range []string{"platform/cpu", "platform/mock", "platform/cuda"} {
			e, ok := targets[backend]
			require.True(t, ok, "expected a separate engine -> %s edge, not one collapsed into a single platform-level blob", backend)
			assert.True(t, model.EdgeApproximate(e))
			assert.Equal(t, 1, model.EdgeWeight(e), "still one call site per destination -- the boundary fix must not reintroduce the fan-out-inflates-weight bug either")
		}
	})
	// TestGraph_DirLevel_AmbiguousFallbackNamesTheExplainingInterface is the
	// same three-backend fan-out as the fallback-dedup test above, except
	// Free is now a declared interface method every backend's own type
	// actually implements -- so the ambiguity graphEdges still has to flag
	// is explained, not just approximate: the exported edge should name the
	// interface, directly answering "are these different platforms all
	// implementing the same interface shown as the same thing."
	t.Run("DirLevel_AmbiguousFallbackNamesTheExplainingInterface", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile("go.mod", []byte("module example.com/fanout\n\ngo 1.22\n"), 0644))
		require.NoError(t, os.MkdirAll("contract", 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cpu"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "mock"), 0755))
		require.NoError(t, os.MkdirAll(filepath.Join("platform", "cuda"), 0755))
		require.NoError(t, os.MkdirAll("engine", 0755))

		require.NoError(t, os.WriteFile(filepath.Join("contract", "backend.go"), []byte("package contract\n\ntype Backend interface {\n\tFree()\n}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("engine", "engine.go"), []byte("package engine\n\nfunc Cleanup() {\n\tFree()\n}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cpu", "cpu.go"), []byte("package cpu\n\ntype CPU struct{}\n\nfunc (c *CPU) Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "mock", "mock.go"), []byte("package mock\n\ntype Mock struct{}\n\nfunc (m *Mock) Free() {}\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join("platform", "cuda", "cuda.go"), []byte("package cuda\n\ntype CUDA struct{}\n\nfunc (c *CUDA) Free() {}\n"), 0644))

		database := cwdDB(t, "")
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("contract", "backend.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("engine", "engine.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cpu", "cpu.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "mock", "mock.go")))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("platform", "cuda", "cuda.go")))

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)

		var edge *gwmodel.Edge
		for i, e := range scope.Edges {
			if e.From == "engine" && e.To == "platform" {
				edge = &scope.Edges[i]
			}
		}
		require.NotNil(t, edge, "expected an engine -> platform edge from the ambiguous Free() call")
		assert.True(t, model.EdgeApproximate(*edge))
		assert.Equal(t, "Backend", model.EdgeInterface(*edge))
	})
	// query graph's own build path (Graph -> graph -> graphEdges) resolves an
	// edge's source/target by looking its name up among indexed Nodes (see
	// sourceFileFor/nodesNamed in graph.go) -- since an excluded file
	// never produces a Node, a call into it just fails to resolve, exactly like
	// a call into any other name the graph doesn't know (an external
	// dependency). This proves that end-to-end rather than assuming it from
	// reading the code: Graph must not error, and the excluded symbol (Helper)
	// must never surface as a real graph node. graphChildren's own "file" level
	// still lists app_test.go itself as a bare directory entry (it walks the
	// filesystem, not the index, the same way FilePaths deliberately does --
	// see its own doc comment) but with zero weight and no descriptor, which is
	// the pre-existing, correct behaviour for any file nothing indexed
	// anything from -- not something this feature needs to change.
	t.Run("EndToEndWithExcludedFiles", func(t *testing.T) {
		root := t.TempDir()
		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {\n\tHelper()\n}\n")
		writeSourceFile(t, root, "app_test.go", "package app\n\nfunc Helper() {}\n")

		database := dbOn(t, folderStore(t, root))

		require.NoError(t, database.Index(t.Context(), ""))

		for _, level := range []string{"dir", "file"} {
			g, err := database.GetGraph(t.Context(), ".", level)
			require.NoError(t, err, "Graph(%q): %v", level, err)
			for _, n := range g.Nodes {
				assert.NotEqual(t, "Helper", model.NodeName(n), "level %q: the excluded symbol must not surface as a graph node: %+v", level, n)
				if n.ID == "app_test.go" {
					assert.Zero(t, model.NodeWeight(n), "level %q: app_test.go should carry no indexed weight", level)
				}
			}
		}
	})
	t.Run("GoWorkspace_DirLevelEdgeIsExactNotApproximate", func(t *testing.T) {
		database := setupWorkspaceFixture(t)

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)

		var edge *gwmodel.Edge
		for i, e := range scope.Edges {
			if e.From == "app" && e.To == "lib" {
				edge = &scope.Edges[i]
			}
		}
		require.NotNil(t, edge, "expected an app -> lib edge from util.Helper()")
		assert.False(t, model.EdgeApproximate(*edge), "resolved via the workspace's own lib/go.mod, not the bare-name fallback")
		assert.Equal(t, 1, model.EdgeWeight(*edge))
	})
}

func TestNewNode(t *testing.T) {
	t.Run("FoldsFieldsIntoAttributes", func(t *testing.T) {
		n := newNode("cmd/app", "app", "file", 7, false)
		assert.Equal(t, "cmd/app", n.ID)
		assert.Equal(t, map[string]string{model.AttrName: "app", model.AttrKind: "file", model.AttrWeight: "7"}, n.Attributes)
	})
	t.Run("ExternalIsMarked", func(t *testing.T) {
		n := newNode("x", "x", "dir", 0, true)
		assert.Equal(t, "true", n.Attributes[model.AttrExternal])
	})
	t.Run("NonExternalHasNoExternalKey", func(t *testing.T) {
		n := newNode("x", "x", "dir", 0, false)
		assert.NotContains(t, n.Attributes, model.AttrExternal)
	})
}

func TestNewEdge(t *testing.T) {
	t.Run("PlainEdge", func(t *testing.T) {
		e := newEdge("a", "b", 3, false, "")
		assert.Equal(t, "a", e.From)
		assert.Equal(t, "b", e.To)
		assert.Equal(t, map[string]string{model.AttrWeight: "3"}, e.Attributes)
	})
	t.Run("ApproximateWithInterface", func(t *testing.T) {
		e := newEdge("a", "b", 1, true, "Closer")
		assert.Equal(t, "true", e.Attributes[model.AttrApproximate])
		assert.Equal(t, "Closer", e.Attributes[model.AttrInterface])
	})
	t.Run("InterfaceWithoutApproximate", func(t *testing.T) {
		e := newEdge("a", "b", 1, false, "Closer")
		assert.NotContains(t, e.Attributes, model.AttrApproximate)
		assert.Equal(t, "Closer", e.Attributes[model.AttrInterface])
	})
}

func TestGraphOwner(t *testing.T) {
	tests := []struct {
		name              string
		root, level, path string
		want              string
	}{
		{"DirLevelFirstSegment", ".", "dir", "cmd/app.go", "cmd"},
		{"DirLevelDeepPath", ".", "dir", "internal/util/util.go", "internal"},
		{"DirLevelBelowARoot", "internal", "dir", "internal/util/util.go", "internal/util"},
		{"DirLevelFileDirectlyInRootHasNoDirOwner", ".", "dir", "main.go", "main.go"},
		{"DirLevelPathIsRoot", "cmd", "dir", "cmd", ""},
		{"DirLevelOutsideRoot", "cmd", "dir", "internal/x.go", ""},
		{"FileLevelDirectChild", "cmd", "file", "cmd/app.go", "cmd/app.go"},
		{"FileLevelNestedFileBelongsToNoFile", "cmd", "file", "cmd/sub/x.go", ""},
		{"FileLevelOutsideRoot", "cmd", "file", "other/x.go", ""},
		{"FileLevelRootDot", ".", "file", "main.go", "main.go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, graphOwner(tt.root, tt.level, tt.path))
		})
	}
}

func TestDB_graphChildren(t *testing.T) {
	database := setupGraphFixture(t)
	require.NoError(t, os.MkdirAll("node_modules", 0755))
	require.NoError(t, os.WriteFile("README.md", []byte("x"), 0644))

	t.Run("DirLevelListsSubdirectoriesWithoutNoise", func(t *testing.T) {
		got, err := database.graphChildren(t.Context(), ".", "dir")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"cmd", "internal", "pkgx", "pkgy"}, got)
	})
	t.Run("FileLevelListsOnlyFilesDirectlyInside", func(t *testing.T) {
		got, err := database.graphChildren(t.Context(), ".", "file")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"README.md", "go.mod"}, got)
	})
	t.Run("IdsAreBuiltFromRootAsGiven", func(t *testing.T) {
		got, err := database.graphChildren(t.Context(), "internal", "dir")
		require.NoError(t, err)
		assert.Equal(t, []string{"internal/util"}, got)
	})
	t.Run("MissingRootIsAnError", func(t *testing.T) {
		_, err := database.graphChildren(t.Context(), "nope", "dir")
		assert.ErrorContains(t, err, "failed to read nope")
	})
	t.Run("lists the folders", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"sub/leaf/a.go": "package leaf\n", "sub/b.go": "package sub\n"})
		got, err := dbOn(t, st).graphChildren(t.Context(), "sub", "dir")
		require.NoError(t, err)
		assert.Equal(t, []string{"sub/leaf"}, got)
		got, err = dbOn(t, st).graphChildren(t.Context(), "sub", "file")
		require.NoError(t, err)
		assert.Equal(t, []string{"sub/b.go"}, got)
	})
}

func TestDB_sourceFileFor(t *testing.T) {
	database := setupGraphFixture(t)
	t.Run("the file defining a name, empty for an unknown one", func(t *testing.T) {
		assert.Equal(t, filepath.Join("internal", "util", "util.go"), database.sourceFileFor("Helper"))
		assert.Empty(t, database.sourceFileFor("NoSuchFunction"))
		assert.Contains(t, []string{filepath.Join("pkgx", "stray.go"), filepath.Join("pkgy", "stray.go")}, database.sourceFileFor("Stray"), "an ambiguous name picks one of its definitions")
	})
}

func TestDB_graphEdges(t *testing.T) {
	database := setupGraphFixture(t)
	dirOwner := func(path string) string {
		id := graphOwner(".", "dir", path)
		switch id {
		case "cmd", "internal", "pkgx", "pkgy":
			return id
		}
		return ""
	}

	t.Run("ExactCallsAreAggregatedWithoutApproximation", func(t *testing.T) {
		edges := database.graphEdges(t.Context(), "dir", dirOwner)
		byPair := map[[2]string]gwmodel.Edge{}
		for _, e := range edges {
			byPair[[2]string{e.From, e.To}] = e
		}
		e, ok := byPair[[2]string{"cmd", "internal"}]
		require.True(t, ok)
		assert.False(t, model.EdgeApproximate(e))
		assert.Equal(t, 1, model.EdgeWeight(e))
	})
	t.Run("AmbiguousCallsFanOutOncePerOwnerAndAreApproximate", func(t *testing.T) {
		edges := database.graphEdges(t.Context(), "dir", dirOwner)
		byPair := map[[2]string]gwmodel.Edge{}
		for _, e := range edges {
			byPair[[2]string{e.From, e.To}] = e
		}
		for _, dst := range []string{"pkgx", "pkgy"} {
			e, ok := byPair[[2]string{"cmd", dst}]
			require.True(t, ok, dst)
			assert.True(t, model.EdgeApproximate(e))
			assert.Equal(t, 1, model.EdgeWeight(e))
		}
	})
	t.Run("ExternalCallsAreDropped", func(t *testing.T) {
		for _, e := range database.graphEdges(t.Context(), "dir", dirOwner) {
			assert.NotContains(t, []string{e.From, e.To}, "fmt")
		}
		assert.Len(t, database.graphEdges(t.Context(), "dir", dirOwner), 3, "cmd->internal, cmd->pkgx, cmd->pkgy and nothing for fmt.Println")
	})
	t.Run("EdgesAreSortedByFromThenTo", func(t *testing.T) {
		edges := database.graphEdges(t.Context(), "dir", dirOwner)
		sorted := sort.SliceIsSorted(edges, func(i, j int) bool {
			if edges[i].From != edges[j].From {
				return edges[i].From < edges[j].From
			}
			return edges[i].To < edges[j].To
		})
		assert.True(t, sorted)
	})
	t.Run("NothingOwnedMeansNoEdges", func(t *testing.T) {
		assert.Empty(t, database.graphEdges(t.Context(), "dir", func(string) string { return "" }))
	})
	t.Run("SelfEdgesAreDropped", func(t *testing.T) {
		assert.Empty(t, database.graphEdges(t.Context(), "dir", func(string) string { return "everything" }))
	})
}

func TestDB_describeNodes(t *testing.T) {
	database := descriptorFixture(t)
	_, _, err := database.UpdateDescriptor(t.Context(), "core", "Core.", DescriptorOptions{})
	require.NoError(t, err)

	t.Run("sets descriptions and status, leaves external and undescribable nodes alone", func(t *testing.T) {
		g := gwmodel.Graph{Nodes: []gwmodel.Node{
			newNode("core", "core", "dir", 1, false),
			newNode("web", "web", "dir", 1, false),
			newNode("elsewhere", "elsewhere", "dir", 0, true),
			newNode("does/not/exist", "exist", "dir", 0, false),
		}}
		database.describeNodes(t.Context(), &g)

		assert.Equal(t, "Core.", g.Nodes[0].Description)
		assert.Equal(t, model.StatusOK, g.Nodes[0].Attributes[model.AttrStatus])
		assert.Empty(t, g.Nodes[1].Description)
		assert.Equal(t, model.StatusMissing, g.Nodes[1].Attributes[model.AttrStatus], "nobody described it")
		assert.NotContains(t, g.Nodes[2].Attributes, model.AttrStatus, "external nodes are not described")
		assert.NotContains(t, g.Nodes[3].Attributes, model.AttrStatus, "a node that cannot be described is left alone")
	})
}

func TestDB_graph(t *testing.T) {
	database := setupGraphFixture(t)

	t.Run("EmptyLevelMeansDir", func(t *testing.T) {
		g, err := database.graph(t.Context(), ".", "")
		require.NoError(t, err)
		assert.Equal(t, "dir", g.Attributes[model.AttrLevel])
	})
	t.Run("UnknownLevelIsAnError", func(t *testing.T) {
		_, err := database.graph(t.Context(), ".", "galaxy")
		assert.ErrorContains(t, err, "unknown graph level")
	})
	t.Run("NodeWeightsCountTheSymbolsBelowEachChild", func(t *testing.T) {
		g, err := database.graph(t.Context(), ".", "dir")
		require.NoError(t, err)
		weights := map[string]int{}
		for _, n := range g.Nodes {
			weights[n.ID] = model.NodeWeight(n)
		}
		assert.Equal(t, 1, weights["cmd"], "run")
		assert.Equal(t, 2, weights["internal"], "Helper and Format")
		assert.Equal(t, 1, weights["pkgx"])
	})
	t.Run("NodesAreSortedByID", func(t *testing.T) {
		g, err := database.graph(t.Context(), ".", "dir")
		require.NoError(t, err)
		assert.True(t, sort.SliceIsSorted(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID }))
	})
	t.Run("SymbolLevelDelegatesToTheSymbolGraph", func(t *testing.T) {
		g, err := database.graph(t.Context(), "cmd/app.go", "symbol")
		require.NoError(t, err)
		assert.Equal(t, "symbol", g.Attributes[model.AttrLevel])
	})
	t.Run("MissingRootIsAnError", func(t *testing.T) {
		_, err := database.graph(t.Context(), "nope", "dir")
		assert.Error(t, err)
	})
}

// setupGraphFixture builds a tiny real Go module on disk and indexes it,
// shaped to exercise every rung of callTarget's priority order at once:
//
//	go.mod                          module example.com/proj
//	cmd/app.go                      package main -- calls fmt.Println (external),
//	                                 util.Helper (qualified import -- rule 3),
//	                                 and a bare Stray() that's genuinely
//	                                 ambiguous (defined in both pkgx and pkgy)
//	internal/util/util.go           package util -- Helper, Format
//	pkgx/stray.go, pkgy/stray.go    each: func Stray() {}
//
// t.Chdir roots the module at dir so go.mod-relative resolution (see
// resolveGoModule) behaves exactly as it does for the real CLI, and every
// FilePath recorded below is relative -- matching what `miner index .`
// itself produces, not an absolute path.
func setupGraphFixture(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	require.NoError(t, os.WriteFile("go.mod", []byte("module example.com/proj\n\ngo 1.22\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join("cmd"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("internal", "util"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("pkgx"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("pkgy"), 0755))

	appSrc := `package main

import (
	"fmt"

	"example.com/proj/internal/util"
)

func run() {
	fmt.Println("start")
	util.Helper()
	Stray()
}
`
	utilSrc := `package util

func Helper() {}

func Format() {}
`
	require.NoError(t, os.WriteFile(filepath.Join("cmd", "app.go"), []byte(appSrc), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("internal", "util", "util.go"), []byte(utilSrc), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("pkgx", "stray.go"), []byte("package pkgx\n\nfunc Stray() {}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("pkgy", "stray.go"), []byte("package pkgy\n\nfunc Stray() {}\n"), 0644))

	database := cwdDB(t, "")
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("cmd", "app.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("internal", "util", "util.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("pkgx", "stray.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("pkgy", "stray.go")))
	return database
}
