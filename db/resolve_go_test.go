package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

func goDB(t *testing.T, root string) *DB {
	t.Helper()
	return dbOn(t, folderStore(t, root))
}

func TestReadGoModModulePath(t *testing.T) {
	read := func(t *testing.T, content string) string {
		st := newStore(t)
		writeStore(t, st, map[string]string{"go.mod": content})
		return readGoModModulePath(t.Context(), st, "go.mod")
	}

	t.Run("ReadsTheModuleLine", func(t *testing.T) {
		assert.Equal(t, "example.com/proj", read(t, "module example.com/proj\n\ngo 1.22\n"))
	})
	t.Run("ToleratesLeadingSpaceAndCRLF", func(t *testing.T) {
		assert.Equal(t, "example.com/proj", read(t, "  module   example.com/proj  \r\ngo 1.22\r\n"))
	})
	t.Run("ModuleLineAfterOtherDirectives", func(t *testing.T) {
		assert.Equal(t, "example.com/late", read(t, "// comment\ngo 1.22\nmodule example.com/late\n"))
	})
	t.Run("NoModuleLineIsEmpty", func(t *testing.T) {
		assert.Empty(t, read(t, "go 1.22\n"))
	})
	t.Run("EmptyFileIsEmpty", func(t *testing.T) {
		assert.Empty(t, read(t, ""))
	})
	t.Run("MissingFileIsEmpty", func(t *testing.T) {
		assert.Empty(t, readGoModModulePath(t.Context(), newStore(t), "go.mod"))
	})
	t.Run("OnlyTheFirstModuleLineCounts", func(t *testing.T) {
		assert.Equal(t, "first", read(t, "module first\nmodule second\n"))
	})
}

func TestDB_resolveGoModule(t *testing.T) {
	t.Run("ReadsGoModUnderRootDir", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"go.mod": "module example.com/proj\n"})
		assert.Equal(t, "example.com/proj", goDB(t, root).resolveGoModule(t.Context()))
	})
	t.Run("NoGoModIsEmpty", func(t *testing.T) {
		assert.Empty(t, goDB(t, t.TempDir()).resolveGoModule(t.Context()))
	})
	t.Run("ResultIsCachedForTheLifeOfTheDB", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"go.mod": "module example.com/one\n"})
		database := goDB(t, root)
		require.Equal(t, "example.com/one", database.resolveGoModule(t.Context()))

		writeFiles(t, root, map[string]string{"go.mod": "module example.com/two\n"})
		assert.Equal(t, "example.com/one", database.resolveGoModule(t.Context()), "go.mod cannot change mid-run")
	})
	t.Run("MissingResultIsCachedToo", func(t *testing.T) {
		root := t.TempDir()
		database := goDB(t, root)
		require.Empty(t, database.resolveGoModule(t.Context()))
		writeFiles(t, root, map[string]string{"go.mod": "module example.com/late\n"})
		assert.Empty(t, database.resolveGoModule(t.Context()))
	})
}

func TestParseGoWorkUse(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{"SingleLineForm", "go 1.22\n\nuse ./coder\n", []string{"./coder"}},
		{"BlockForm", "go 1.22\n\nuse (\n\t./coder\n\t./miner\n)\n", []string{"./coder", "./miner"}},
		{"MixedForms", "use ./a\nuse (\n./b\n./c\n)\nuse ./d\n", []string{"./a", "./b", "./c", "./d"}},
		{"CommentsAndBlanksAreSkipped", "// top\nuse (\n\n\t// inner\n\t./a\n)\n", []string{"./a"}},
		{"NoUseDirective", "go 1.22\n", nil},
		{"EmptyContent", "", nil},
		{"CRLFLineEndings", "use (\r\n\t./a\r\n)\r\n", []string{"./a"}},
		{"OtherDirectivesAreIgnored", "go 1.22\nreplace x => ../x\nuse ./a\n", []string{"./a"}},
		{"DirectoryAfterTheBlockIsNotUse", "use (\n./a\n)\n./stray\n", []string{"./a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseGoWorkUse(tt.content))
		})
	}
}

func TestDB_loadGoWorkspace(t *testing.T) {
	t.Run("MapsEachUsedModuleToItsDirectory", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"go.work":      "go 1.22\n\nuse (\n\t./coder\n\t./miner\n)\n",
			"coder/go.mod": "module github.com/x/coder\n",
			"miner/go.mod": "module github.com/x/miner\n",
		})
		got := goDB(t, root).loadGoWorkspace(t.Context())
		assert.Equal(t, map[string]string{
			"github.com/x/coder": filepath.Clean("./coder"),
			"github.com/x/miner": filepath.Clean("./miner"),
		}, got)
	})
	t.Run("NoGoWorkIsNil", func(t *testing.T) {
		assert.Nil(t, goDB(t, t.TempDir()).loadGoWorkspace(t.Context()))
	})
	t.Run("MemberWithoutGoModIsSkipped", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"go.work":     "use (\n./real\n./ghost\n)\n",
			"real/go.mod": "module example.com/real\n",
		})
		assert.Equal(t, map[string]string{"example.com/real": filepath.Clean("./real")}, goDB(t, root).loadGoWorkspace(t.Context()))
	})
	t.Run("ResultIsCached", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"go.work": "use ./a\n", "a/go.mod": "module example.com/a\n"})
		database := goDB(t, root)
		first := database.loadGoWorkspace(t.Context())
		require.Len(t, first, 1)

		writeFiles(t, root, map[string]string{"go.work": "use (\n./a\n./b\n)\n", "b/go.mod": "module example.com/b\n"})
		assert.Equal(t, first, database.loadGoWorkspace(t.Context()))
	})
}

func TestDB_resolveGoImportPath(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":         "module example.com/proj\n",
		"go.work":        "use ./sibling\n",
		"sibling/go.mod": "module example.com/sibling\n",
	})
	database := goDB(t, root)

	tests := []struct {
		name         string
		path         string
		wantDir      string
		wantExternal bool
	}{
		{"PackageInsideTheProjectModule", "example.com/proj/internal/util", "internal/util", false},
		{"TheModuleRootItself", "example.com/proj", ".", false},
		{"WorkspaceMemberRoot", "example.com/sibling", "sibling", false},
		{"PackageInsideAWorkspaceMember", "example.com/sibling/pkg/x", "sibling/pkg/x", false},
		{"StandardLibrary", "fmt", "", true},
		{"ThirdParty", "github.com/other/lib", "", true},
		{"SharedPrefixIsNotTheModule", "example.com/project-two/x", "", true},
		{"EmptyPath", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, external := database.resolveGoImportPath(t.Context(), tt.path)
			assert.Equal(t, tt.wantDir, dir)
			assert.Equal(t, tt.wantExternal, external)
		})
	}

	t.Run("NoModuleAtAllMakesEverythingExternal", func(t *testing.T) {
		dir, external := goDB(t, t.TempDir()).resolveGoImportPath(t.Context(), "example.com/proj/x")
		assert.Empty(t, dir)
		assert.True(t, external)
	})
}

// setupWorkspaceFixture builds a real go.work workspace on disk -- two
// sibling modules, "app" and "lib", each with its own go.mod (no shared
// go.mod at the root, only go.work), and indexes both from the workspace
// root. This is the exact shape a monorepo like gpuer/ has: several
// independently-modded projects tied together by one go.work rather than
// one module -- and the case resolveGoModule's own single "go.mod" read
// can't cover at all, which is what silently degraded a workspace-rooted
// index to almost entirely Approximate edges before loadGoWorkspace
// existed (see GRAPH-VIEW-PLAN.md and resolve_go.go's own doc comment).
func setupWorkspaceFixture(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	require.NoError(t, os.WriteFile("go.work", []byte("go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join("app"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("lib", "util"), 0755))

	require.NoError(t, os.WriteFile(filepath.Join("app", "go.mod"), []byte("module example.com/app\n\ngo 1.22\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("lib", "go.mod"), []byte("module example.com/lib\n\ngo 1.22\n"), 0644))

	appSrc := `package main

import "example.com/lib/util"

func run() {
	util.Helper()
}
`
	require.NoError(t, os.WriteFile(filepath.Join("app", "main.go"), []byte(appSrc), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("lib", "util", "util.go"), []byte("package util\n\nfunc Helper() {}\n"), 0644))

	database := cwdDB(t, "")
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("app", "main.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("lib", "util", "util.go")))
	return database
}

// FuzzParseGoWorkUse reads an arbitrary go.work: never a panic, and never more
// directories than it has lines.
func FuzzParseGoWorkUse(f *testing.F) {
	f.Add("go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n")
	f.Add("use ./one // comment\n")
	f.Add("use (\n")
	f.Fuzz(func(t *testing.T, content string) {
		assert.LessOrEqual(t, len(parseGoWorkUse(content)), strings.Count(content, "\n")+1)
	})
}

// FuzzReadGoModModulePath reads an arbitrary go.mod: never a panic, and the
// module path is part of the file.
func FuzzReadGoModModulePath(f *testing.F) {
	f.Add("module example.com/proj\n\ngo 1.22\n")
	f.Add("// x\nmodule   spaced  \n")
	f.Add("")
	f.Fuzz(func(t *testing.T, content string) {
		st := newStore(t)
		writeStore(t, st, map[string]string{"go.mod": content})
		got := readGoModModulePath(t.Context(), st, "go.mod")
		assert.True(t, strings.Contains(content, got))
	})
}
