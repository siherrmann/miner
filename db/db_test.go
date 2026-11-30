package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
	"github.com/siherrmann/miner/store/lock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_UseLayout(t *testing.T) {
	t.Run("keeps every miner file in the data folder", func(t *testing.T) {
		database := descriptorFixture(t)
		entries, err := database.Layout.Store.List(t.Context(), "", false)
		require.NoError(t, err)
		for _, e := range entries {
			assert.False(t, strings.HasPrefix(e.Name(), ".miner"), "found %s beside the project", e.Name())
		}
		_, err = database.Layout.Store.Stat(t.Context(), ".coder/index.gob.index")
		assert.NoError(t, err)
	})
	t.Run("the data folder is not indexed", func(t *testing.T) {
		t.Chdir(t.TempDir())
		require.NoError(t, os.MkdirAll("state/inner", 0o755))
		require.NoError(t, os.WriteFile("state/inner/stray.go", []byte("package x\nfunc Stray() {}\n"), 0o644))
		require.NoError(t, os.WriteFile("main.go", []byte("package main\nfunc main() {}\n"), 0o644))

		database := cwdDB(t, "state/inner")
		require.NoError(t, database.Index(t.Context(), "."))

		assert.NotNil(t, database.findNode("main"))
		assert.Nil(t, database.findNode("Stray"), "what is inside the data folder is not part of the project")
	})
	t.Run("a layout without a store is refused", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		assert.Error(t, database.UseLayout(t.Context(), Layout{Cache: t.TempDir()}))
	})
}

func TestCleanPath(t *testing.T) {
	t.Run("turns a caller's path into a store path", func(t *testing.T) {
		p := `./a\b/../c.go`
		require.Error(t, cleanPath(&p), "a .. element is refused")
		p = `./a\b/c.go`
		require.NoError(t, cleanPath(&p))
		assert.Equal(t, "a/b/c.go", p)
	})
	t.Run("refuses a path that leaves the project", func(t *testing.T) {
		p := "../etc/passwd"
		assert.ErrorIs(t, cleanPath(&p), store.ErrBadPath)
	})
	t.Run("refuses the root", func(t *testing.T) {
		p := "."
		assert.ErrorIs(t, cleanPath(&p), store.ErrBadPath)
	})
}

func TestDB_Index(t *testing.T) {
	// The walk has to honour .gitignore for files as well as directories, which
	// is the half a directory list cannot reach: a .env is a file, and it is the
	// reason this is a default rather than an option.
	t.Run("HonoursGitignore", func(t *testing.T) {
		root := t.TempDir()

		write := func(rel, content string) {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
		}

		writeGitignore(t, root, "secrets.go\ngenerated/\n")
		write("src/keep.go", "package src\n\nfunc KeptFunction() {}\n")
		write("secrets.go", "package main\n\nfunc LeakedCredential() {}\n")
		write("generated/gen.go", "package generated\n\nfunc GeneratedFunction() {}\n")

		database := dbOn(t, folderStore(t, root))
		database.UseGitignore = true

		require.NoError(t, database.Index(t.Context(), ""))

		assert.Contains(t, database.nodes, "KeptFunction", "ordinary source should be indexed")
		assert.NotContains(t, database.nodes, "LeakedCredential", "a gitignored FILE must not be indexed -- this is the .env case")
		assert.NotContains(t, database.nodes, "GeneratedFunction", "a gitignored directory must not be indexed")
	})
	// Turning it off restores the previous behaviour exactly, which is what
	// --no-gitignore is for: a repository whose .gitignore hides generated code
	// the agent genuinely needs to read.
	t.Run("WithoutGitignore", func(t *testing.T) {
		root := t.TempDir()
		writeGitignore(t, root, "generated/\n")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "generated"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "generated", "gen.go"),
			[]byte("package generated\n\nfunc GeneratedFunction() {}\n"), 0o644))

		database := dbOn(t, folderStore(t, root))
		database.UseGitignore = false

		require.NoError(t, database.Index(t.Context(), ""))
		assert.Contains(t, database.nodes, "GeneratedFunction", "--no-gitignore should index what .gitignore hides")
	})
	// The index is where the exclusion has to happen: a name that is not indexed
	// is genuinely not a known name, and every layer above agrees. Filtering
	// later would leave the graph answering questions the value sets refuse.
	t.Run("SkipsIgnoredDirectories", func(t *testing.T) {
		root := t.TempDir()

		write := func(rel, content string) {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
		}

		write("src/keep.go", "package src\n\nfunc KeptFunction() {}\n")
		write("node_modules/dep/skip.go", "package dep\n\nfunc SkippedFunction() {}\n")
		write("generated/gen.go", "package generated\n\nfunc GeneratedFunction() {}\n")

		database := dbOn(t, folderStore(t, root))
		database.Ignore = NewIgnoreSet(true, "generated")

		require.NoError(t, database.Index(t.Context(), ""))

		assert.Contains(t, database.nodes, "KeptFunction", "source outside the ignored directories should be indexed")
		assert.NotContains(t, database.nodes, "SkippedFunction", "node_modules should not be indexed")
		assert.NotContains(t, database.nodes, "GeneratedFunction", "an --ignore directory should not be indexed")
	})
	// Indexing a directory that is itself named like a skipped one means that
	// directory. Refusing it would index nothing while looking like success.
	t.Run("NeverSkipsItsOwnRoot", func(t *testing.T) {
		root := t.TempDir()
		buildDir := filepath.Join(root, "build")
		require.NoError(t, os.MkdirAll(buildDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(buildDir, "x.go"), []byte("package build\n\nfunc InsideBuild() {}\n"), 0o644))

		database := dbOn(t, folderStore(t, root))
		database.Ignore = NewIgnoreSet(true)

		require.NoError(t, database.Index(t.Context(), "build"))
		assert.Contains(t, database.nodes, "InsideBuild", "the walk root must be indexed however it is named")
	})
	// This is the generalization the hardcoded "!strings.HasSuffix(path,
	// \"_test.go\")" check in Index used to be limited to: every
	// supported language gets its own test-file convention excluded by default,
	// not just Go. It also proves the exclusion happens where it has to -- a
	// symbol from an excluded file never becomes a Node, and (because the
	// excluded file is never parsed at all) it never contributes an Edge as a
	// caller either.
	t.Run("SkipsDefaultTestFilePatternsAcrossLanguages", func(t *testing.T) {
		root := t.TempDir()

		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {\n\tHelper()\n}\n")
		writeSourceFile(t, root, "app_test.go", "package app\n\nfunc Helper() {}\n")

		writeSourceFile(t, root, "calc.py", "def compute():\n    helper()\n")
		writeSourceFile(t, root, "test_calc.py", "def helper():\n    pass\n")

		database := dbOn(t, folderStore(t, root))

		require.NoError(t, database.Index(t.Context(), ""))

		assert.Contains(t, database.nodes, "Run", "app.go should be indexed")
		assert.NotContains(t, database.nodes, "Helper", "app_test.go (*_test.go) should not be indexed")
		assert.Contains(t, database.nodes, "compute", "calc.py should be indexed")
		assert.NotContains(t, database.nodes, "helper", "test_calc.py (test_*.py) should not be indexed")

		for _, e := range database.edges {
			assert.NotContains(t, []string{"Helper", "helper"}, e.Source, "an excluded test file must never contribute an edge as a caller")
		}
	})
	// A filesystem that cannot store a resource fork natively (an external
	// drive, a network share, a zip extracted from a Mac) leaves a "._foo.go"
	// AppleDouble sidecar next to "foo.go". It is binary, not source, no
	// matter what its extension claims -- see DefaultJunkFilePatterns.
	t.Run("SkipsAppleDoubleJunkFiles", func(t *testing.T) {
		root := t.TempDir()

		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {}\n")
		// A real resource fork is binary; a NUL byte is enough to prove this
		// file is never handed to the Go lexer at all.
		writeSourceFile(t, root, "._app.go", "\x00\x00garbage not go source\x00")

		database := dbOn(t, folderStore(t, root))

		require.NoError(t, database.Index(t.Context(), ""))
		assert.Contains(t, database.nodes, "Run", "app.go should be indexed")
	})
	// .minerignore is semantically distinct from .gitignore: a file can be
	// tracked in git (calc_helpers.go here is not anything .gitignore would ever
	// have an opinion on) and still not belong in the dependency graph -- an
	// internal fixture, a generated file a project doesn't want touched, etc.
	t.Run("HonoursMinerignore", func(t *testing.T) {
		root := t.TempDir()

		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {\n\tGeneratedHelper()\n}\n")
		writeSourceFile(t, root, "internal/generated.go", "package internal\n\nfunc GeneratedHelper() {}\n")
		writeMinerignore(t, root, "internal/generated.go\n")

		database := dbOn(t, folderStore(t, root))

		require.NoError(t, database.Index(t.Context(), ""))

		assert.Contains(t, database.nodes, "Run", "app.go should be indexed")
		assert.NotContains(t, database.nodes, "GeneratedHelper", ".minerignore should exclude internal/generated.go")
		for _, e := range database.edges {
			assert.NotEqual(t, "GeneratedHelper", e.Source, "the .minerignore'd file must never contribute an edge as a caller, got %+v", e)
		}
	})
	// --no-minerignore (UseMinerignore = false) restores the behaviour a project
	// with no .minerignore mechanism at all would have -- the file it names is
	// indexed again -- while leaving the *default* test-file patterns (Exclude)
	// untouched, since those are a separate knob (see NewExcludeSet /
	// --no-default-ignores).
	t.Run("WithoutMinerignore", func(t *testing.T) {
		root := t.TempDir()

		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {\n\tGeneratedHelper()\n}\n")
		writeSourceFile(t, root, "internal/generated.go", "package internal\n\nfunc GeneratedHelper() {}\n")
		writeSourceFile(t, root, "app_test.go", "package app\n\nfunc Helper() {}\n")
		writeMinerignore(t, root, "internal/generated.go\n")

		database := dbOn(t, folderStore(t, root))
		database.UseMinerignore = false

		require.NoError(t, database.Index(t.Context(), ""))

		assert.Contains(t, database.nodes, "GeneratedHelper", "--no-minerignore should index what .minerignore would have hidden")
		assert.NotContains(t, database.nodes, "Helper", "--no-minerignore must not turn off the default test-file patterns")
	})
	// A project can also extend the default test patterns from the CLI, the
	// same way --ignore extends defaultIgnoreDirs -- this is --exclude's own
	// contract, exercised at the DB level (cmd/index.go just wires the flag
	// value into NewExcludeSet the same way).
	t.Run("HonoursExcludeFlagPatterns", func(t *testing.T) {
		root := t.TempDir()

		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {\n\tFixtureHelper()\n}\n")
		writeSourceFile(t, root, "fixture.go", "package app\n\nfunc FixtureHelper() {}\n")

		database := dbOn(t, folderStore(t, root))
		database.Exclude = NewExcludeSet(true, "fixture.go")

		require.NoError(t, database.Index(t.Context(), ""))

		assert.NotContains(t, database.nodes, "FixtureHelper", "--exclude fixture.go should keep it out of the index")
		assert.Contains(t, database.nodes, "Run", "app.go should still be indexed")
	})
	// A project with neither a .minerignore nor either flag must see no
	// behaviour change beyond what the default test patterns already generalize
	// -- ordinary source is indexed exactly as before.
	t.Run("MinerignoreDefaultsDoNotAffectOrdinaryProjects", func(t *testing.T) {
		root := t.TempDir()
		writeSourceFile(t, root, "app.go", "package app\n\nfunc Run() {}\n")

		database := dbOn(t, folderStore(t, root))

		require.NoError(t, database.Index(t.Context(), ""))
		assert.Contains(t, database.nodes, "Run", "a project with no .minerignore should index normally")
	})
	// Index on a store records store paths and resolves a qualified import
	// against the store's own go.mod, without the process's working directory
	// playing any part.
	t.Run("ResolvesAgainstTheStoresOwnGoMod", func(t *testing.T) {
		dir := t.TempDir()
		writeRootDirFixture(t, dir)

		database := dbOn(t, folderStore(t, dir))
		require.NoError(t, database.Index(t.Context(), "."))

		scope, err := database.GetGraph(t.Context(), ".", "dir")
		require.NoError(t, err)

		var ids []string
		for _, n := range scope.Nodes {
			ids = append(ids, n.ID)
		}
		assert.ElementsMatch(t, []string{"cmd", "internal"}, ids, "child IDs are store paths")

		var foundEdge bool
		for _, e := range scope.Edges {
			if e.From == "cmd" && e.To == "internal" {
				foundEdge = true
				assert.False(t, model.EdgeApproximate(e), "the qualified import must resolve exactly -- proves resolveGoModule read the store's go.mod")
			}
		}
		assert.True(t, foundEdge, "expected a cmd -> internal edge from util.Helper()")
	})
	// Index never descends into a symlinked directory (a store does not list
	// links), so a node defined only on the far side of one must never appear
	// in the graph.
	t.Run("NeverIndexesThroughASymlinkedDirectory", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc Main() {}"), 0644))

		outside := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(outside, "hidden.go"), []byte("package outside\nfunc Hidden() {}"), 0644))
		linkDir(t, outside, filepath.Join(root, "elsewhere"))

		database := dbOn(t, folderStore(t, root))
		require.NoError(t, database.Index(t.Context(), ""))

		assert.NotNil(t, database.findNode("Main"))
		assert.Nil(t, database.findNode("Hidden"), "must never have parsed a file reached only through the symlink")
	})
	t.Run("indexes a project, and a subfolder of it", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{
			"go.mod":          "module example.com/p\n",
			"app/app.go":      "package app\n\nfunc Run() { Helper() }\n",
			"app/app_test.go": "package app\n\nfunc TestIt() {}\n",
			"lib/lib.go":      "package lib\n\nfunc Helper() {}\n",
			"gen/gen.go":      "package gen\n\nfunc Generated() {}\n",
			".gitignore":      "gen/\n",
			"docs/README.md":  "# p\n",
		})
		database := dbOn(t, st)
		require.NoError(t, database.Index(t.Context(), ""))
		assert.Equal(t, "app/app.go", database.findNode("Run").FilePath)
		assert.NotNil(t, database.findNode("Helper"))
		assert.Nil(t, database.findNode("TestIt"), "test files are excluded")
		assert.Nil(t, database.findNode("Generated"), ".gitignore is read from the store")

		sub := dbOn(t, st)
		require.NoError(t, sub.Index(t.Context(), "lib"))
		assert.Nil(t, sub.findNode("Run"))
		assert.Equal(t, "lib/lib.go", sub.findNode("Helper").FilePath)
	})
}

// loadedFromIndex saves database's graph and returns a fresh DB on the same
// store, with a cache of its own, that has only the saved index behind it
// (nothing parsed in memory).
func loadedFromIndex(t *testing.T, database *DB) *DB {
	t.Helper()
	require.NoError(t, database.SaveIndex(t.Context()))
	cold := dbOn(t, database.Layout.Store)
	require.NoError(t, cold.LoadIndex(t.Context()))
	return cold
}

func TestNew(t *testing.T) {
	t.Run("StartsEmptyWithDefaults", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		require.NotNil(t, database)
		assert.Empty(t, database.nodes)
		assert.Empty(t, database.varIndex)
		assert.Empty(t, database.edges)
		assert.Empty(t, database.imports)
		assert.NotNil(t, database.nodes)
		assert.NotNil(t, database.cleaner)
		assert.True(t, database.UseGitignore)
		assert.True(t, database.UseMinerignore)
		assert.True(t, database.Ignore.Skip("node_modules"))
		assert.Nil(t, database.History, "history is opt-in")
		assert.Nil(t, database.Blacklist, "the blacklist is opt-in")
	})
	t.Run("EachCallIsIndependent", func(t *testing.T) {
		a, err := New(nil)
		require.NoError(t, err)
		b, err := New(nil)
		require.NoError(t, err)
		a.nodes["X"] = []*model.Node{{Name: "X"}}
		assert.Empty(t, b.nodes)
	})
}

func TestDB_Close(t *testing.T) {
	t.Run("WithoutAnIndexIsANoop", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		assert.NoError(t, database.Close())
	})
	t.Run("ReleasesALoadedIndex", func(t *testing.T) {
		database, _ := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		assert.NoError(t, cold.Close())
	})
}

func TestDB_decodeNodeFromMmap(t *testing.T) {
	t.Run("NoIndexIsAnError", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		_, err = database.decodeNodeFromMmap(0)
		assert.ErrorContains(t, err, "mmap data not loaded")
	})
	t.Run("DecodesTheNodeAtAnIndexedOffset", func(t *testing.T) {
		database, _ := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		offsets := cold.index.NodeOffsets["Helper"]
		require.Len(t, offsets, 1)
		node, err := cold.decodeNodeFromMmap(offsets[0])
		require.NoError(t, err)
		assert.Equal(t, "Helper", node.Name)
		assert.Equal(t, "func", node.Type)
	})
	t.Run("OffsetBeyondTheDataIsAnError", func(t *testing.T) {
		database, _ := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		_, err := cold.decodeNodeFromMmap(1 << 40)
		assert.Error(t, err)
	})
}

func TestDB_hydrateAllNodes(t *testing.T) {
	t.Run("LoadsEveryIndexedNodeAndVariable", func(t *testing.T) {
		database, _ := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		require.Empty(t, cold.nodes)

		cold.hydrateAllNodes()
		for _, name := range []string{"Shape", "Square", "Blob", "Helper", "Area"} {
			assert.Contains(t, cold.nodes, name)
		}
		assert.Contains(t, cold.varIndex, "local")
	})
	t.Run("KeepsWhatIsAlreadyCached", func(t *testing.T) {
		database, _ := newShapesDB(t)
		cold := loadedFromIndex(t, database)
		marker := &model.Node{Name: "Helper", Type: "func", FilePath: "cached.go"}
		cold.nodes["Helper"] = []*model.Node{marker}
		cold.hydrateAllNodes()
		assert.Equal(t, []*model.Node{marker}, cold.nodes["Helper"])
	})
	t.Run("WithoutAnIndexChangesNothing", func(t *testing.T) {
		database, _ := newShapesDB(t)
		before := len(database.nodes)
		database.hydrateAllNodes()
		assert.Len(t, database.nodes, before)
	})
}

func TestDB_candidateFiles(t *testing.T) {
	t.Run("FromTheInMemoryGraph", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		database.nodes["F"] = []*model.Node{{Name: "F", FilePath: "a.go"}, {Name: "F", FilePath: ""}}
		database.varIndex["v"] = []*model.Node{{Name: "v", FilePath: "b.go"}, {Name: "v", FilePath: "a.go"}}
		assert.ElementsMatch(t, []string{"a.go", "b.go"}, database.candidateFiles(t.Context()))
	})
	t.Run("EmptyGraphHasNoFiles", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		assert.Empty(t, database.candidateFiles(t.Context()))
	})
	t.Run("FromALoadedIndexPlusUnparsedFilesOnDisk", func(t *testing.T) {
		database, path := newShapesDB(t)
		dir := filepath.Dir(path)
		readme := filepath.Join(dir, "README.md")
		require.NoError(t, os.WriteFile(readme, []byte("# hi"), 0644))

		cold := loadedFromIndex(t, database)
		files := cold.candidateFiles(t.Context())
		assert.Contains(t, files, path)
		assert.Contains(t, files, readme, "unparsed files are included, as store paths")
	})
}

func TestDB_withUnindexedFiles(t *testing.T) {
	t.Run("WithoutAnIndexReturnsTheKnownFilesUntouched", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		known := []string{"a.go"}
		assert.Equal(t, known, database.withUnindexedFiles(t.Context(), known))
	})
	t.Run("AddsOnlyFilesNotAlreadyKnown", func(t *testing.T) {
		database, path := newShapesDB(t)
		dir := filepath.Dir(path)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte("all:"), 0644))

		cold := loadedFromIndex(t, database)
		out := cold.withUnindexedFiles(t.Context(), []string{path})
		assert.Contains(t, out, path)
		assert.Contains(t, out, filepath.Join(dir, "Makefile"))
		count := 0
		for _, p := range out {
			if p == path {
				count++
			}
		}
		assert.Equal(t, 1, count, "a known file is not listed twice")
	})
}

func TestDB_parseFile(t *testing.T) {
	t.Run("IndexesFunctionsAndImports", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "a.go")
		require.NoError(t, os.WriteFile(path, []byte("package a\n\nimport \"fmt\"\n\nfunc Hi() { fmt.Println() }\n"), 0644))
		require.NoError(t, database.parseFile(t.Context(), path))

		node := database.findNode("Hi")
		require.NotNil(t, node)
		assert.Equal(t, path, node.FilePath)
		require.Len(t, database.imports[path], 1)
		assert.Equal(t, "fmt", database.imports[path][0].Path)
	})
	t.Run("ReparseReplacesThePreviousNodes", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "a.go")
		require.NoError(t, os.WriteFile(path, []byte("package a\n\nfunc Old() {}\n"), 0644))
		require.NoError(t, database.parseFile(t.Context(), path))
		require.NoError(t, os.WriteFile(path, []byte("package a\n\nfunc New() {}\n"), 0644))
		require.NoError(t, database.parseFile(t.Context(), path))

		assert.Nil(t, database.findNode("Old"))
		assert.NotNil(t, database.findNode("New"))
	})
	t.Run("reads the file", func(t *testing.T) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"pkg/a.go": "package a\n\nfunc Rel() {}\n"})
		database := dbOn(t, st)
		require.NoError(t, database.parseFile(t.Context(), "pkg/a.go"))
		node := database.findNode("Rel")
		require.NotNil(t, node)
		assert.Equal(t, "pkg/a.go", node.FilePath)
	})
	t.Run("MissingFileIsAnError", func(t *testing.T) {
		database, dir := setupTestDB(t)
		assert.ErrorContains(t, database.parseFile(t.Context(), filepath.Join(dir, "none.go")), "failed to read file")
	})
}

func TestDB_parseContent(t *testing.T) {
	t.Run("records the content as the given path", func(t *testing.T) {
		database, _ := setupTestDB(t)
		require.NoError(t, database.parseContent("shown/as.go", []byte("package a\n\nfunc Split() {}\n")))
		node := database.findNode("Split")
		require.NotNil(t, node)
		assert.Equal(t, "shown/as.go", node.FilePath)
		assert.Contains(t, database.imports, "shown/as.go")
	})
	t.Run("a file type without a grammar is skipped without error", func(t *testing.T) {
		database, _ := setupTestDB(t)
		assert.NoError(t, database.parseContent("Makefile", []byte("all:\n")))
		assert.Empty(t, database.nodes)
	})
	t.Run("an unsupported file drops only its own old nodes", func(t *testing.T) {
		database, _ := setupTestDB(t)
		require.NoError(t, database.parseContent("x.go", []byte("package a\n\nfunc Gone() {}\n")))
		require.NoError(t, database.parseContent("x.go.unknownext", []byte("nothing")))
		assert.NotNil(t, database.findNode("Gone"), "only the stored path is purged")
	})
	t.Run("call edges are recorded", func(t *testing.T) {
		database, _ := setupTestDB(t)
		require.NoError(t, database.parseContent("c.go", []byte("package a\n\nfunc A() {}\n\nfunc B() { A() }\n")))
		assert.Equal(t, []string{"B"}, database.callerNames("A"))
	})
}

func TestRelativeToRoot(t *testing.T) {
	t.Run("the whole store is the root", func(t *testing.T) {
		assert.Equal(t, "a/b.go", relativeToRoot("", "a/b.go"))
	})
	t.Run("a path below a folder root is relative to it", func(t *testing.T) {
		assert.Equal(t, "b/c.go", relativeToRoot("a", "a/b/c.go"))
	})
}

func TestUnderSkipped(t *testing.T) {
	skipped := map[string]bool{"a/gen": true}
	t.Run("a path below a skipped folder is skipped", func(t *testing.T) {
		assert.True(t, underSkipped(skipped, "", "a/gen/x/y.go"))
	})
	t.Run("a path beside it is not", func(t *testing.T) {
		assert.False(t, underSkipped(skipped, "", "a/genx/y.go"))
		assert.False(t, underSkipped(skipped, "", "a/y.go"))
	})
	t.Run("the walk root itself is never looked at", func(t *testing.T) {
		assert.False(t, underSkipped(map[string]bool{"a": true}, "a", "a/y.go"))
	})
}

func TestIsGeneratedFromTempl(t *testing.T) {
	files := map[string]bool{"v/page.templ": true, "v/page_templ.go": true, "v/hand_templ.go": true}
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"GeneratedNextToItsSource", "v/page_templ.go", true},
		{"HandWrittenWithoutSource", "v/hand_templ.go", false},
		{"OrdinaryGoFile", "v/page.go", false},
		{"TemplSourceItself", "v/page.templ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isGeneratedFromTempl(tt.path, files))
		})
	}
}

func TestDB_Supports(t *testing.T) {
	database, err := New(nil)
	require.NoError(t, err)
	t.Run("a file of a language with a grammar", func(t *testing.T) {
		assert.True(t, database.Supports(filepath.Join("pkg", "a.go")))
	})
	t.Run("a file without a grammar", func(t *testing.T) {
		assert.False(t, database.Supports("logo.png"))
		assert.False(t, database.Supports("Makefile"))
	})
}

func TestDB_Engine(t *testing.T) {
	t.Run("the engine that parses the index", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		require.NotNil(t, database.Engine())
		assert.Contains(t, database.Engine().Grammars, ".go")
	})
}

func TestDB_WalkFiles(t *testing.T) {
	st := newStore(t)
	writeStore(t, st, map[string]string{
		"pkg/a.go":            "package pkg\n",
		"pkg/notes.txt":       "notes\n",
		"node_modules/x/i.js": "x\n",
		"gen/skip.go":         "package gen\n",
		"pkg/sub/.gitignore":  "local.go\n",
		"pkg/sub/local.go":    "package sub\n",
		"pkg/sub/kept.go":     "package sub\n",
		".gitignore":          "gen/\n",
		"v/page.templ":        "x",
		"v/page_templ.go":     "package v\n",
	})

	t.Run("every file the ignore rules let through, by its store path, in order", func(t *testing.T) {
		var got []string
		require.NoError(t, dbOn(t, st).WalkFiles(t.Context(), "", func(e store.Entry) error {
			assert.False(t, e.Dir)
			got = append(got, e.Path)
			return nil
		}))
		assert.Equal(t, []string{".gitignore", "pkg/a.go", "pkg/notes.txt", "pkg/sub/.gitignore", "pkg/sub/kept.go", "v/page.templ"}, got)
	})
	t.Run("a folder is walked on its own", func(t *testing.T) {
		var got []string
		require.NoError(t, dbOn(t, st).WalkFiles(t.Context(), "pkg/sub", func(e store.Entry) error {
			got = append(got, e.Path)
			return nil
		}))
		assert.Equal(t, []string{"pkg/sub/.gitignore", "pkg/sub/kept.go"}, got, "the .gitignore of the walk root applies")
	})
	t.Run("an error of fn stops the walk and is returned", func(t *testing.T) {
		stop := errors.New("stop")
		calls := 0
		err := dbOn(t, st).WalkFiles(t.Context(), "", func(store.Entry) error {
			calls++
			return stop
		})
		assert.ErrorIs(t, err, stop)
		assert.Equal(t, 1, calls)
	})
	t.Run("a missing folder is an error", func(t *testing.T) {
		err := dbOn(t, st).WalkFiles(t.Context(), "none", func(store.Entry) error { return nil })
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("a path that leaves the store is refused", func(t *testing.T) {
		err := dbOn(t, st).WalkFiles(t.Context(), "../x", func(store.Entry) error { return nil })
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestDB_loadIgnores(t *testing.T) {
	database, _ := setupTestDB(t)
	writeStore(t, database.Layout.Store, map[string]string{".gitignore": "a\n", ".minerignore": "b\n"})
	files := map[string]bool{".gitignore": true, ".minerignore": true}
	t.Run("reads the root's ignore files", func(t *testing.T) {
		database.loadIgnores(t.Context(), "", files)
		require.NotNil(t, database.gitignore)
		assert.True(t, database.gitignore.Match("a", false))
		require.NotNil(t, database.minerignore)
		assert.True(t, database.minerignore.Match("b", false))
	})
	t.Run("turned off, .gitignore is not read", func(t *testing.T) {
		database.UseGitignore, database.UseMinerignore, database.Exclude = false, false, nil
		database.loadIgnores(t.Context(), "", files)
		assert.Nil(t, database.gitignore)
		assert.Nil(t, database.minerignore)
	})
}

func TestDB_skipDir(t *testing.T) {
	database, _ := setupTestDB(t)
	database.gitignore = &Gitignore{}
	database.gitignore.AddPatterns([]string{"out/"}, "")
	t.Run("a folder of the ignore list is skipped", func(t *testing.T) {
		assert.True(t, database.skipDir(t.Context(), "a/node_modules", "a/node_modules", nil))
	})
	t.Run("a gitignored folder is skipped", func(t *testing.T) {
		assert.True(t, database.skipDir(t.Context(), "out", "out", nil))
	})
	t.Run("another folder is walked and its ignore file taken in", func(t *testing.T) {
		writeStore(t, database.Layout.Store, map[string]string{"src/.gitignore": "x.go\n"})
		assert.False(t, database.skipDir(t.Context(), "src", "src", map[string]bool{"src/.gitignore": true}))
		assert.True(t, database.gitignore.Match("src/x.go", false))
	})
}

// linkDir makes link a directory link to target, the way the platform lets a test
// do it without special rights: a symlink where those are allowed, a junction on
// Windows (where creating a symlink needs Developer Mode or elevation, and a
// junction needs nothing). Miner treats the two the same -- it recognises a link
// and never follows it -- so a test of "a path through a link" is the same test
// with either. Only directory links are made: Windows has no unprivileged file
// link, so tests reach a file through a linked directory instead.
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	require.NoError(t, makeDirLink(target, link))
}

// makeDirLink creates a directory link: a junction (mklink /J) on Windows, a symlink elsewhere.
func makeDirLink(target, link string) error {
	if runtime.GOOS != "windows" {
		return os.Symlink(target, link)
	}
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink /J: %w: %s", err, out)
	}
	return nil
}

// writeRootDirFixture writes the same tiny module setupGraphFixture builds
// (a qualified cross-directory import, so both resolveGoModule and
// graphChildren/graphOwner are actually exercised) to dir, without
// t.Chdir-ing into it: the store of dir is all a DB needs.
func writeRootDirFixture(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/rootdir\n\ngo 1.22\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "cmd"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "internal", "util"), 0755))

	appSrc := "package main\n\nimport \"example.com/rootdir/internal/util\"\n\nfunc run() {\n\tutil.Helper()\n}\n"
	utilSrc := "package util\n\nfunc Helper() {}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmd", "app.go"), []byte(appSrc), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "internal", "util", "util.go"), []byte(utilSrc), 0644))
}

// FuzzDB_parseContent indexes arbitrary source files of a few languages: a
// file may yield nothing, never a panic, and every node it yields is from it.
func FuzzDB_parseContent(f *testing.F) {
	f.Add("package p\n\nfunc A() { B() }\n", ".go")
	f.Add("def go():\n    pass\n", ".py")
	f.Add("function run() {\n\thelper();\n}\n", ".js")
	f.Add("package p\n\nfunc (", ".go")
	f.Fuzz(func(t *testing.T, content, ext string) {
		if ext != ".go" && ext != ".py" && ext != ".js" {
			ext = ".go"
		}
		database, err := New(nil)
		require.NoError(t, err)
		if err := database.parseContent("f"+ext, []byte(content)); err != nil {
			return
		}
		for _, nodes := range database.nodes {
			for _, n := range nodes {
				assert.Equal(t, "f"+ext, n.FilePath)
			}
		}
	})
}

func TestDB_Size(t *testing.T) {
	t.Run("counts the names and the call edges", func(t *testing.T) {
		database, dir := setupTestDB(t)
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, "a.go"), Content: "package a\n\nfunc A() { B() }\n\nfunc B() {}\n"}))
		names, edges := database.Size()
		assert.Equal(t, 2, names)
		assert.Equal(t, 1, edges)
	})
}

func TestDB_Lock(t *testing.T) {
	t.Run("a second database of the store waits until the first unlocks", func(t *testing.T) {
		st := newStore(t)
		first, second := dbOn(t, st), dbOn(t, st)
		second.Layout.LockTimeout = 150 * time.Millisecond
		require.NoError(t, first.Lock(t.Context()))

		assert.ErrorIs(t, second.Lock(t.Context()), lock.ErrBusy, "the wait ends with the timeout")

		require.NoError(t, first.Unlock(t.Context()))
		require.NoError(t, second.Lock(t.Context()))
		assert.NoError(t, second.Unlock(t.Context()))
	})
	t.Run("the wait ends with the context", func(t *testing.T) {
		st := newStore(t)
		first, second := dbOn(t, st), dbOn(t, st)
		require.NoError(t, first.Lock(t.Context()))
		defer first.Unlock(t.Context())
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		assert.ErrorIs(t, second.Lock(ctx), context.DeadlineExceeded)
	})
	t.Run("locking twice holds one lock", func(t *testing.T) {
		database := dbOn(t, newStore(t))
		require.NoError(t, database.Lock(t.Context()))
		require.NoError(t, database.Lock(t.Context()))
		assert.NoError(t, database.Unlock(t.Context()))
	})
}

func TestDB_Unlock(t *testing.T) {
	t.Run("is safe without a lock", func(t *testing.T) {
		database, _ := setupTestDB(t)
		assert.NoError(t, database.Unlock(t.Context()))
	})
	t.Run("frees the lock file", func(t *testing.T) {
		database := dbOn(t, newStore(t))
		require.NoError(t, database.Lock(t.Context()))
		require.NoError(t, database.Unlock(t.Context()))
		_, err := database.Layout.Store.Stat(t.Context(), database.Layout.Lock())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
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

// newLayout is a layout of the project store st with a fresh cache folder of
// its own, the way a second machine sharing st would see it.
func newLayout(t testing.TB, st store.Store) Layout {
	t.Helper()
	return Layout{Store: st, Cache: t.TempDir()}
}

// dbOn is a DB on the project store st with a layout of its own.
func dbOn(t testing.TB, st store.Store) *DB {
	t.Helper()
	database, err := New(nil)
	require.NoError(t, err)
	require.NoError(t, database.UseLayout(t.Context(), newLayout(t, st)))
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	return database
}

// setupTestDB is a DB on the store of a fresh local folder that is also the
// working directory of the test, and that folder's path relative to it, "":
// filepath.Join(dir, "a.go") is then both the store path a DB method takes
// and the path os.ReadFile reads.
func setupTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	t.Chdir(t.TempDir())
	return cwdDB(t, ""), ""
}

// cwdDB is a DB on the store of the working directory, with its data folder
// at dataDir ("" = the default) and a cache folder of its own.
func cwdDB(t *testing.T, dataDir string) *DB {
	t.Helper()
	database, err := New(nil)
	require.NoError(t, err)
	require.NoError(t, database.UseLayout(t.Context(), cwdLayout(t, dataDir)))
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	return database
}

// cwdLayout is a layout of the store of the working directory with its data
// folder at dataDir and a fresh cache folder.
func cwdLayout(t *testing.T, dataDir string) Layout {
	t.Helper()
	wd, err := os.Getwd()
	require.NoError(t, err)
	l := newLayout(t, folderStore(t, wd))
	l.Dir = dataDir
	return l
}

// writeStore writes the files (store path -> content) into st.
func writeStore(t testing.TB, st store.Store, files map[string]string) {
	t.Helper()
	for p, content := range files {
		require.NoError(t, st.Write(t.Context(), p, []byte(content)))
	}
}

// readStore reads the store file p of st.
func readStore(t testing.TB, st store.Store, p string) string {
	t.Helper()
	data, err := st.Read(t.Context(), p)
	require.NoError(t, err)
	return string(data)
}

// writeSourceFile writes content to the file rel below the local folder root.
func writeSourceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
}

// historyOn is dbOn with the history of its layout recording every change.
func historyOn(t *testing.T, st store.Store) *DB {
	t.Helper()
	database := dbOn(t, st)
	h, err := OpenHistory(t.Context(), database.Layout)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, h.Close(context.Background())) })
	database.History = h
	return database
}

// lastOp is the op and path of the newest change of the history.
func lastOp(t *testing.T, database *DB) (model.ChangeOp, string) {
	t.Helper()
	recs, err := database.History.ListChange(t.Context(), model.ChangeFilter{})
	require.NoError(t, err)
	require.NotEmpty(t, recs)
	last := recs[0]
	for _, r := range recs {
		if r.Seq > last.Seq {
			last = r
		}
	}
	return last.Op, last.Path
}

// missing reports whether the store has nothing at p.
func missing(t *testing.T, st store.Store, p string) bool {
	t.Helper()
	_, err := st.Stat(t.Context(), p)
	if errors.Is(err, store.ErrNotFound) {
		return true
	}
	require.NoError(t, err)
	return false
}
