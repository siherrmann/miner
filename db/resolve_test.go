package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_callTarget(t *testing.T) {
	t.Run("Rule2_SameFile", func(t *testing.T) {
		database := setupGraphFixture(t)

		// Helper and Format are both declared in util.go itself -- the most
		// local, always-safe case, resolved without ever consulting imports or
		// even leaving the file.
		edge := &model.Edge{Source: "Helper", Target: "Format", Type: "calls"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("internal", "util", "util.go"))
		assert.False(t, resolved.Approximate)
		assert.False(t, resolved.External)
		assert.Equal(t, "internal/util", resolved.TargetDir)
		assert.Equal(t, filepath.Join("internal", "util", "util.go"), resolved.TargetFile)
	})
	t.Run("Rule3_SamePackage", func(t *testing.T) {
		database := setupCrossFileFixture(t)

		// Helper is declared in gopkg/b.go, called bare from gopkg/a.go -- a
		// different file, but the same Go package, which Go itself makes
		// automatically visible with no import: rule 3 resolves this exactly.
		edge := &model.Edge{Source: "Run", Target: "Helper", Type: "calls"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("gopkg", "a.go"))
		assert.False(t, resolved.Approximate)
		assert.Equal(t, filepath.Join("gopkg"), resolved.TargetDir)
		assert.Equal(t, filepath.Join("gopkg", "b.go"), resolved.TargetFile)
	})
	// TestResolveCall_LanguageScoping_NonGoSiblingFileNeedsImport is a
	// regression test for the gap found while explaining rule 3 to the user:
	// before samePackageExts existed, the same-directory rule fired
	// unconditionally for every language, so a JS file calling a bare name
	// only defined in a *sibling* file of the same directory resolved exactly
	// -- even though JS grants no such thing; every file is its own module and
	// always needs an explicit import, even for a neighbor two files over.
	// helper() here is defined in two different JS directories and imported
	// from neither, so the only honest answer is Approximate (rule 6) -- if
	// the same-directory rule still wrongly applied to .js, this would instead
	// resolve exactly to jspkg/b.js, the same false precision the "platform"
	// fan-out investigation (see handler/architecture.go's fanoutSources in
	// coder) was built to catch, just one rule earlier.
	t.Run("LanguageScoping_NonGoSiblingFileNeedsImport", func(t *testing.T) {
		database := setupCrossFileFixture(t)

		edge := &model.Edge{Source: "run", Target: "helper", Type: "calls"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("jspkg", "a.js"))
		assert.True(t, resolved.Approximate)
	})
	t.Run("Rule4_QualifiedImport", func(t *testing.T) {
		database := setupGraphFixture(t)

		edge := &model.Edge{Source: "run", Target: "Helper", Type: "calls", Qualifier: "util"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("cmd", "app.go"))
		assert.False(t, resolved.Approximate)
		assert.False(t, resolved.External)
		assert.Equal(t, "internal/util", resolved.TargetDir)
		assert.Equal(t, filepath.Join("internal", "util", "util.go"), resolved.TargetFile)
	})
	t.Run("External", func(t *testing.T) {
		database := setupGraphFixture(t)

		edge := &model.Edge{Source: "run", Target: "Println", Type: "calls", Qualifier: "fmt"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("cmd", "app.go"))
		assert.True(t, resolved.External)
		assert.False(t, resolved.Approximate)
		assert.Equal(t, "", resolved.TargetDir)
	})
	t.Run("Rule6_FallsBackWhenUnresolved", func(t *testing.T) {
		database := setupGraphFixture(t)

		// Bare, unqualified, and not defined anywhere near cmd/app.go -- the
		// only thing left is the historical global-name guess.
		edge := &model.Edge{Source: "run", Target: "Stray", Type: "calls"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("cmd", "app.go"))
		assert.True(t, resolved.Approximate)
		assert.Equal(t, "", resolved.TargetDir)
	})
	t.Run("QualifierNotAKnownImport_FallsThrough", func(t *testing.T) {
		database := setupGraphFixture(t)

		// "recv.Method()" where recv is a local variable, not an import alias
		// -- rule 4 must not claim this (it isn't a package qualifier), so it
		// falls through past rule 4. Stray is genuinely ambiguous (defined in
		// both pkgx and pkgy), so it still ends up Approximate at rule 6.
		edge := &model.Edge{Source: "run", Target: "Stray", Type: "calls", Qualifier: "recv"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("cmd", "app.go"))
		assert.True(t, resolved.Approximate)
	})
	t.Run("Rule5_SingleCandidateIsNotApproximate", func(t *testing.T) {
		database := setupGraphFixture(t)

		// "recv.Helper()" where recv isn't an import alias (rule 4 doesn't
		// apply) and Helper isn't in cmd's own package either (rules 2/3 don't
		// apply) -- but Helper is defined exactly once anywhere in the
		// project (internal/util/util.go), so there was never a real choice to
		// get wrong: this must resolve exactly, not fall all the way to
		// Approximate the way a genuinely ambiguous name (like Stray, above)
		// does.
		edge := &model.Edge{Source: "run", Target: "Helper", Type: "calls", Qualifier: "recv"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("cmd", "app.go"))
		assert.False(t, resolved.Approximate)
		assert.Equal(t, "internal/util", resolved.TargetDir)
		assert.Equal(t, filepath.Join("internal", "util", "util.go"), resolved.TargetFile)
	})
	t.Run("Rule6_ExplainedByInterface", func(t *testing.T) {
		database := setupInterfaceFixture(t)

		edge := &model.Edge{Source: "SendData", Target: "Write", Type: "calls"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("caller", "caller.go"))

		assert.True(t, resolved.Approximate)
		assert.Equal(t, "Writer", resolved.Interface)
	})
	t.Run("GoWorkspace_ResolvesCrossModuleImport", func(t *testing.T) {
		database := setupWorkspaceFixture(t)

		edge := &model.Edge{Source: "run", Target: "Helper", Type: "calls", Qualifier: "util"}
		resolved := database.callTarget(t.Context(), edge, filepath.Join("app", "main.go"))

		require.False(t, resolved.Approximate, "a workspace member's import should resolve exactly, not fall back to the bare-name guess")
		require.False(t, resolved.External)
		assert.Equal(t, "lib/util", resolved.TargetDir)
		assert.Equal(t, filepath.Join("lib", "util", "util.go"), resolved.TargetFile)
	})
}

func TestDB_explainingInterface(t *testing.T) {
	t.Run("CoincidentalNameCollisionIsNotExplained", func(t *testing.T) {
		// Stray is defined in both pkgx and pkgy (see setupGraphFixture), but
		// neither implements any interface declaring a "Stray" method -- a
		// bare name collision, not polymorphism, so explainingInterface must
		// say so by returning "".
		database := setupGraphFixture(t)
		assert.Equal(t, "", database.explainingInterface("Stray"))
	})
}

func TestDB_interfacesDeclaring(t *testing.T) {
	database := setupInterfaceFixture(t)

	t.Run("FindsTheInterfaceListingTheMethod", func(t *testing.T) {
		assert.Equal(t, []string{"Writer"}, database.interfacesDeclaring("Write"))
	})
	t.Run("UnknownMethodHasNone", func(t *testing.T) {
		assert.Empty(t, database.interfacesDeclaring("Nope"))
	})
	t.Run("SeveralInterfacesAreSorted", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join("contract", "more.go"), []byte(
			"package contract\n\ntype Alpha interface {\n\tWrite(p []byte)\n}\n\ntype Zeta interface {\n\tWrite(p []byte)\n}\n"), 0644))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("contract", "more.go")))
		assert.Equal(t, []string{"Alpha", "Writer", "Zeta"}, database.interfacesDeclaring("Write"))
	})
	t.Run("OnlyWholeMethodNamesMatch", func(t *testing.T) {
		assert.Empty(t, database.interfacesDeclaring("Writ"))
		assert.Empty(t, database.interfacesDeclaring("Write2"))
	})
	t.Run("ATypeWithTheMethodIsNotAnInterface", func(t *testing.T) {
		for _, name := range database.interfacesDeclaring("Write") {
			assert.NotEqual(t, "AWriter", name)
		}
	})
}

func TestEffectiveAlias(t *testing.T) {
	tests := []struct {
		name string
		imp  model.Import
		want string
	}{
		{"ExplicitAliasWins", model.Import{Alias: "str", Path: "strings"}, "str"},
		{"LastPathSegment", model.Import{Path: "github.com/x/lib/util"}, "util"},
		{"StdlibPath", model.Import{Path: "fmt"}, "fmt"},
		{"NestedStdlibPath", model.Import{Path: "net/http"}, "http"},
		{"AlwaysSlashSeparated", model.Import{Path: `a\b`}, `a\b`},
		{"EmptyPath", model.Import{}, "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, effectiveAlias(tt.imp))
		})
	}
}

func TestDB_resolveImportPath(t *testing.T) {
	database := setupGraphFixture(t)

	t.Run("GoFileResolvesThroughTheGoModule", func(t *testing.T) {
		dir, external := database.resolveImportPath(t.Context(), "cmd/app.go", "example.com/proj/internal/util")
		assert.Equal(t, "internal/util", dir)
		assert.False(t, external)
	})
	t.Run("TemplFileIsAlsoGo", func(t *testing.T) {
		dir, external := database.resolveImportPath(t.Context(), "views/page.templ", "example.com/proj/internal/util")
		assert.Equal(t, "internal/util", dir)
		assert.False(t, external)
	})
	t.Run("GoStdlibIsExternal", func(t *testing.T) {
		dir, external := database.resolveImportPath(t.Context(), "cmd/app.go", "fmt")
		assert.Empty(t, dir)
		assert.True(t, external)
	})
	t.Run("LanguageWithoutAResolverIsExternal", func(t *testing.T) {
		for _, file := range []string{"a.js", "b.py", "c.rs", "noext", ""} {
			dir, external := database.resolveImportPath(t.Context(), file, "example.com/proj/internal/util")
			assert.Empty(t, dir, file)
			assert.True(t, external, file)
		}
	})
}

func TestDB_resolveImportedTarget(t *testing.T) {
	database := setupGraphFixture(t)
	importPath := "example.com/proj/internal/util"

	t.Run("PinsTheFileThatDefinesTheTarget", func(t *testing.T) {
		got := database.resolveImportedTarget(t.Context(), "cmd/app.go", "Helper", importPath)
		assert.Equal(t, "internal/util", got.TargetDir)
		assert.Equal(t, filepath.Join("internal", "util", "util.go"), got.TargetFile)
		assert.False(t, got.External)
		assert.False(t, got.Approximate)
	})
	t.Run("TargetNotFoundInThatDirectoryKeepsTheDirectory", func(t *testing.T) {
		got := database.resolveImportedTarget(t.Context(), "cmd/app.go", "Missing", importPath)
		assert.Equal(t, resolvedCall{TargetDir: "internal/util"}, got)
	})
	t.Run("SameNameInAnotherDirectoryIsNotPicked", func(t *testing.T) {
		got := database.resolveImportedTarget(t.Context(), "cmd/app.go", "Stray", importPath)
		assert.Equal(t, resolvedCall{TargetDir: "internal/util"}, got)
	})
	t.Run("ExternalImportIsExternal", func(t *testing.T) {
		assert.Equal(t, resolvedCall{External: true}, database.resolveImportedTarget(t.Context(), "cmd/app.go", "Println", "fmt"))
	})
	t.Run("UnresolvableLanguageIsExternal", func(t *testing.T) {
		assert.Equal(t, resolvedCall{External: true}, database.resolveImportedTarget(t.Context(), "a.py", "helper", "pkg.mod"))
	})
}

func TestDB_resolveCall(t *testing.T) {
	database := setupGraphFixture(t)
	t.Run("a call within its own file resolves there, the directory in OS form", func(t *testing.T) {
		file := filepath.Join("internal", "util", "util.go")
		resolved := database.resolveCall(t.Context(), &model.Edge{Source: "Helper", Target: "Format", Type: "calls"}, file)
		assert.False(t, resolved.Approximate)
		assert.Equal(t, filepath.Dir(file), resolved.TargetDir)
		assert.Equal(t, file, resolved.TargetFile)
	})
	t.Run("a name nobody defines is approximate", func(t *testing.T) {
		resolved := database.resolveCall(t.Context(), &model.Edge{Source: "Helper", Target: "NoSuchFunction", Type: "calls"}, "")
		assert.True(t, resolved.Approximate)
		assert.Empty(t, resolved.TargetFile)
	})
}

// setupCrossFileFixture builds one Go package and one JS "package" (really
// just a directory -- JS has no such concept), each split across two
// files, plus a second JS directory defining the same bare name again --
// so a same-directory, different-file call can be pinned precisely per
// language: Go's rule 3 must resolve it (Go grants that without an
// import); JS's must not (JS scopes visibility per file, so with helper()
// now ambiguous across jspkg/jsother and imported from neither, the only
// honest answer left is rule 6's Approximate).
func setupCrossFileFixture(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	require.NoError(t, os.MkdirAll(filepath.Join("gopkg"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("jspkg"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("jsother"), 0755))

	require.NoError(t, os.WriteFile(filepath.Join("gopkg", "a.go"), []byte("package gopkg\n\nfunc Run() {\n\tHelper()\n}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("gopkg", "b.go"), []byte("package gopkg\n\nfunc Helper() {}\n"), 0644))

	require.NoError(t, os.WriteFile(filepath.Join("jspkg", "a.js"), []byte("function run() {\n\thelper();\n}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("jspkg", "b.js"), []byte("function helper() {}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("jsother", "c.js"), []byte("function helper() {}\n"), 0644))

	database := cwdDB(t, "")
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("gopkg", "a.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("gopkg", "b.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("jspkg", "a.js")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("jspkg", "b.js")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("jsother", "c.js")))
	return database
}

// setupInterfaceFixture builds a Go interface declared in its own package
// plus two unrelated packages each implementing it under their own type
// name -- Stray-shaped ambiguity (the method name is genuinely defined
// twice, nothing above rule 6 can narrow it), but explained: both
// candidates fulfill the same interface, so it is polymorphism, not a
// name collision.
func setupInterfaceFixture(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	require.NoError(t, os.MkdirAll(filepath.Join("contract"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("platforma"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("platformb"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join("caller"), 0755))

	require.NoError(t, os.WriteFile(filepath.Join("contract", "writer.go"), []byte(
		"package contract\n\ntype Writer interface {\n\tWrite(p []byte) (n int, err error)\n}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("platforma", "a.go"), []byte(
		"package platforma\n\ntype AWriter struct{}\n\nfunc (w *AWriter) Write(p []byte) (n int, err error) {\n\treturn 0, nil\n}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("platformb", "b.go"), []byte(
		"package platformb\n\ntype BWriter struct{}\n\nfunc (w *BWriter) Write(p []byte) (n int, err error) {\n\treturn 0, nil\n}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join("caller", "caller.go"), []byte(
		"package caller\n\nfunc SendData(w interface {\n\tWrite(p []byte) (n int, err error)\n}, data []byte) {\n\tw.Write(data)\n}\n"), 0644))

	database := cwdDB(t, "")
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("contract", "writer.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("platforma", "a.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("platformb", "b.go")))
	require.NoError(t, database.parseFile(t.Context(), filepath.Join("caller", "caller.go")))
	return database
}
