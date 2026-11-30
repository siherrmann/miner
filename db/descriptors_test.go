package db

import (
	"bytes"
	"encoding/gob"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_UpdateDescriptor(t *testing.T) {
	t.Run("DirAndFile", func(t *testing.T) {
		database := descriptorFixture(t)

		d, changed, err := database.UpdateDescriptor(t.Context(), "core/agent", "Turn loop.\nOwns planning; not HTTP.", DescriptorOptions{})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, model.KindDir, d.Kind)
		_, _, err = database.UpdateDescriptor(t.Context(), "./core/agent/run.go", "The run loop.", DescriptorOptions{})
		require.NoError(t, err)
		require.NoError(t, database.SaveDescriptors(t.Context()))

		// A second process sees them: the store is persisted, and in the layout's folder.
		fresh := cwdDB(t, ".coder")
		got, err := fresh.GetDescriptor(t.Context(), "core/agent")
		require.NoError(t, err)
		assert.Equal(t, "Turn loop.\nOwns planning; not HTTP.", got.Text)
		assert.Equal(t, model.StatusOK, got.Status)
		assert.Equal(t, "store", got.Source)

		_, _, err = database.UpdateDescriptor(t.Context(), "core/agent", "  ", DescriptorOptions{})
		assert.Error(t, err)
	})
	t.Run("OutsideProjectRefused", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "../elsewhere", "no", DescriptorOptions{Kind: model.KindDir})
		assert.Error(t, err)
	})
	t.Run("WritesDocCommentForExistingSymbol", func(t *testing.T) {
		database := descriptorFixture(t)

		_, changed, err := database.UpdateDescriptor(t.Context(), "core/agent/run.go:helper", "Helps.\nTwo lines.", DescriptorOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		src, err := os.ReadFile("core/agent/run.go")
		require.NoError(t, err)
		assert.Contains(t, string(src), "// Helps.\n// Two lines.\nfunc helper() {}")

		// Replacing an existing comment replaces it rather than stacking one.
		_, _, err = database.UpdateDescriptor(t.Context(), "core/agent/run.go:Run", "Run does a turn.", DescriptorOptions{})
		require.NoError(t, err)
		src, _ = os.ReadFile("core/agent/run.go")
		assert.Contains(t, string(src), "// Run does a turn.\nfunc Run()")
		assert.NotContains(t, string(src), "It plans and acts")

		got, err := database.GetDescriptor(t.Context(), "core/agent/run.go:Run")
		require.NoError(t, err)
		assert.Equal(t, "Run does a turn.", got.Text)
		assert.Equal(t, "comment", got.Source)
		assert.Equal(t, model.StatusOK, got.Status)

		// A comment is the descriptor, so nothing lands in the store for it.
		store, err := database.descs(t.Context())
		require.NoError(t, err)
		assert.Nil(t, store.Get("core/agent/run.go:Run"))
	})
	t.Run("CommentStyleComesFromTheGrammar", func(t *testing.T) {
		database := descriptorFixture(t)
		_, changed, err := database.UpdateDescriptor(t.Context(), "tool.py:go", "Goes.\n\nAfter a gap.", DescriptorOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		src, _ := os.ReadFile("tool.py")
		assert.Equal(t, "# Goes.\n#\n# After a gap.\ndef go():\n    pass\n", string(src))

		got, err := database.GetDescriptor(t.Context(), "tool.py:go")
		require.NoError(t, err)
		assert.Equal(t, "Goes.\n\nAfter a gap.", got.Text)
	})
	t.Run("PlannedSymbolBecomesAComment", func(t *testing.T) {
		database := descriptorFixture(t)

		_, changed, err := database.UpdateDescriptor(t.Context(), "web/new.go:Handler", "Serves the page.", DescriptorOptions{Kind: model.KindFunc})
		require.NoError(t, err)
		assert.False(t, changed)
		got, err := database.GetDescriptor(t.Context(), "web/new.go:Handler")
		require.NoError(t, err)
		assert.Equal(t, model.StatusPlanned, got.Status)

		// The file gets written; the plan is now stale until promoted.
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: "web/new.go", Content: "package web\n\nfunc Handler() {}\n"}))
		got, err = database.GetDescriptor(t.Context(), "web/new.go:Handler")
		require.NoError(t, err)
		assert.Equal(t, model.StatusStale, got.Status)
		assert.Equal(t, "Serves the page.", got.Text)

		_, changed, err = database.UpdateDescriptor(t.Context(), "web/new.go:Handler", got.Text, DescriptorOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		got, _ = database.GetDescriptor(t.Context(), "web/new.go:Handler")
		assert.Equal(t, model.StatusOK, got.Status)
		assert.Equal(t, "comment", got.Source)
	})
	t.Run("ByBareName_PathsWinAndAmbiguityIsRefused", func(t *testing.T) {
		database := descriptorFixture(t)
		require.NoError(t, os.WriteFile("web/other.go", []byte("package web\n\nfunc Serve() {}\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "web/other.go"))
		require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Serve() {}\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "web/serve.go"))

		// Serve is defined twice: refuse, and say which forms would work.
		_, _, err := database.UpdateDescriptor(t.Context(), "Serve", "Serves.", DescriptorOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "web/serve.go:Serve")
		assert.Contains(t, err.Error(), "web/other.go:Serve")

		// A folder called like a function is still the folder.
		require.NoError(t, os.MkdirAll("helper", 0o755))
		got, err := database.GetDescriptor(t.Context(), "helper")
		require.NoError(t, err)
		assert.Equal(t, model.KindDir, got.Kind)

		// A name that is nothing stays what it always was: a planned folder.
		d, _, err := database.UpdateDescriptor(t.Context(), "cmd", "Entrypoints.", DescriptorOptions{})
		require.NoError(t, err)
		assert.Equal(t, model.KindDir, d.Kind)
	})
	t.Run("DescribingAFunctionDoesNotMakeItsFileStale", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core/agent/run.go", "The run loop.", DescriptorOptions{})
		require.NoError(t, err)

		_, changed, err := database.UpdateDescriptor(t.Context(), "helper", "Helps.", DescriptorOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		got, err := database.GetDescriptor(t.Context(), "core/agent/run.go")
		require.NoError(t, err)
		assert.Equal(t, model.StatusOK, got.Status, "adding a doc comment is not a change to what the file is for")

		// A real edit still is one.
		require.NoError(t, os.WriteFile("core/agent/run.go", []byte("package agent\nfunc Run() { println() }\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "core/agent/run.go"))
		got, _ = database.GetDescriptor(t.Context(), "core/agent/run.go")
		assert.Equal(t, model.StatusStale, got.Status)

		// And a file that was already stale stays stale: describing a function is not a review of the file.
		_, _, err = database.UpdateDescriptor(t.Context(), "Run", "Runs.", DescriptorOptions{})
		require.NoError(t, err)
		got, _ = database.GetDescriptor(t.Context(), "core/agent/run.go")
		assert.Equal(t, model.StatusStale, got.Status)
	})
	t.Run("confirm keeps the text and refreshes the fingerprint", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "README.md", "The readme.", DescriptorOptions{})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile("README.md", []byte("changed\n"), 0o644))
		d, changed, err := database.UpdateDescriptor(t.Context(), "README.md", "", DescriptorOptions{Confirm: true})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, "The readme.", d.Text)
		got, err := database.GetDescriptor(t.Context(), "README.md")
		require.NoError(t, err)
		assert.Equal(t, model.StatusOK, got.Status)
	})
	t.Run("confirm with text is refused", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "README.md", "new words", DescriptorOptions{Confirm: true})
		assert.ErrorContains(t, err, "give no text")
	})
}

func TestDB_GetDescriptor(t *testing.T) {
	t.Run("ReadsFullMultiLineComment", func(t *testing.T) {
		database := descriptorFixture(t)
		got, err := database.GetDescriptor(t.Context(), "core/agent/run.go:Run")
		require.NoError(t, err)
		assert.Equal(t, "Run drives one turn.\nIt plans and acts.", got.Text)

		missing, err := database.GetDescriptor(t.Context(), "core/agent/run.go:helper")
		require.NoError(t, err)
		assert.Equal(t, model.StatusMissing, missing.Status)
	})
	t.Run("ByBareNodeName", func(t *testing.T) {
		database := descriptorFixture(t)

		// No file, no line: just the name a node is known by.
		got, err := database.GetDescriptor(t.Context(), "helper")
		require.NoError(t, err)
		assert.Equal(t, "core/agent/run.go:helper", got.Path)
		assert.Equal(t, model.StatusMissing, got.Status)

		_, changed, err := database.UpdateDescriptor(t.Context(), "helper", "Helps.\nTwo lines.", DescriptorOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		src, _ := os.ReadFile("core/agent/run.go")
		assert.Contains(t, string(src), "// Helps.\n// Two lines.\nfunc helper() {}")

		// Updating it again replaces the comment rather than stacking one.
		_, _, err = database.UpdateDescriptor(t.Context(), "helper", "Helps, better.", DescriptorOptions{})
		require.NoError(t, err)
		src, _ = os.ReadFile("core/agent/run.go")
		assert.Contains(t, string(src), "// Helps, better.\nfunc helper() {}")
		assert.NotContains(t, string(src), "Two lines")

		got, err = database.GetDescriptor(t.Context(), "Run")
		require.NoError(t, err)
		assert.Equal(t, "Run drives one turn.\nIt plans and acts.", got.Text)
	})
}

func TestDB_confirmDescriptor(t *testing.T) {
	t.Run("StaleAfterChangeAndConfirm", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "web/serve.go", "Serves.", DescriptorOptions{})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "web", "The web layer.", DescriptorOptions{})
		require.NoError(t, err)

		got, _ := database.GetDescriptor(t.Context(), "web/serve.go")
		assert.Equal(t, model.StatusOK, got.Status)

		require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Serve() { println() }\n"), 0o644))
		got, _ = database.GetDescriptor(t.Context(), "web/serve.go")
		assert.Equal(t, model.StatusStale, got.Status)

		require.NoError(t, os.WriteFile("web/extra.go", []byte("package web\n"), 0o644))
		got, _ = database.GetDescriptor(t.Context(), "web")
		assert.Equal(t, model.StatusStale, got.Status, "a new file changes what a folder holds")

		_, err = database.confirmDescriptor(t.Context(), "web/serve.go")
		require.NoError(t, err)
		_, err = database.confirmDescriptor(t.Context(), "web")
		require.NoError(t, err)
		got, _ = database.GetDescriptor(t.Context(), "web/serve.go")
		assert.Equal(t, model.StatusOK, got.Status)
		got, _ = database.GetDescriptor(t.Context(), "web")
		assert.Equal(t, model.StatusOK, got.Status)

		_, err = database.confirmDescriptor(t.Context(), "README.md")
		assert.Error(t, err, "nothing stored to confirm")
	})
}

func TestDB_ListDescriptor(t *testing.T) {
	fixture := func(t *testing.T) *DB {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "core/agent", "Loop.", DescriptorOptions{})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "cmd/", "Entrypoints.", DescriptorOptions{})
		require.NoError(t, err)
		return database
	}
	t.Run("UnfilteredStatuses", func(t *testing.T) {
		all, err := fixture(t).ListDescriptor(t.Context(), model.DescriptorFilter{})
		require.NoError(t, err)
		byPath := map[string]Described{}
		for _, d := range all {
			byPath[d.Path] = d
		}
		assert.Equal(t, model.StatusOK, byPath["core/agent"].Status)
		assert.Equal(t, model.StatusPlanned, byPath["cmd"].Status)
		assert.Equal(t, model.StatusMissing, byPath["README.md"].Status, "a README is described too, though no grammar parses it")
		assert.Equal(t, model.StatusMissing, byPath["core/agent/run.go:helper"].Status)
		assert.Equal(t, model.StatusOK, byPath["core/agent/run.go:Run"].Status)
		for path := range byPath {
			assert.False(t, strings.HasPrefix(path, ".coder"), "the data folder is not part of the project: %s", path)
		}
	})
	t.Run("FilterByKindAndStatus", func(t *testing.T) {
		missingDirs, err := fixture(t).ListDescriptor(t.Context(), model.DescriptorFilter{Kinds: []string{model.KindDir}, Statuses: []string{model.StatusMissing}})
		require.NoError(t, err)
		var paths []string
		for _, d := range missingDirs {
			paths = append(paths, d.Path)
		}
		assert.Equal(t, []string{".", "core", "web"}, paths)
	})
	t.Run("ScopedToRoot", func(t *testing.T) {
		scoped, err := fixture(t).ListDescriptor(t.Context(), model.DescriptorFilter{Root: "web"})
		require.NoError(t, err)
		require.NotEmpty(t, scoped)
		for _, d := range scoped {
			assert.True(t, d.Path == "web" || strings.HasPrefix(d.Path, "web/"), d.Path)
		}
	})
}

func TestDB_describableFiles(t *testing.T) {
	t.Run("SkipsWhatIsIgnoredOrHasNoProse", func(t *testing.T) {
		t.Chdir(t.TempDir())
		require.NoError(t, os.MkdirAll("node_modules/x", 0o755))
		require.NoError(t, os.MkdirAll("build", 0o755))
		require.NoError(t, os.WriteFile("node_modules/x/i.js", []byte("x"), 0o644))
		require.NoError(t, os.WriteFile("secret.env", []byte("K=1"), 0o644))
		require.NoError(t, os.WriteFile(".gitignore", []byte("secret.env\nbuild/\n"), 0o644))
		require.NoError(t, os.WriteFile("build/out.go", []byte("package b"), 0o644))
		require.NoError(t, os.WriteFile("logo.png", []byte("png"), 0o644))
		require.NoError(t, os.WriteFile("go.sum", []byte("x"), 0o644))
		require.NoError(t, os.WriteFile("main.go", []byte("package main"), 0o644))
		require.NoError(t, os.WriteFile("README.md", []byte("# x"), 0o644))

		database := cwdDB(t, ".coder")
		assert.Equal(t, []string{"README.md", "main.go"}, database.describableFiles(t.Context()))
	})
}

func TestNewDescriptors(t *testing.T) {
	t.Run("starts empty and clean", func(t *testing.T) {
		d := newDescriptors()
		require.NotNil(t, d)
		assert.Empty(t, d.All())
		assert.False(t, d.dirty)
		assert.Nil(t, d.Get("anything"))
	})
}

func TestDescriptorStore_Get(t *testing.T) {
	d := newDescriptors()
	d.put(&Descriptor{Path: "web", Kind: model.KindDir, Text: "The web layer."})

	t.Run("ReturnsTheStoredDescriptor", func(t *testing.T) {
		got := d.Get("web")
		require.NotNil(t, got)
		assert.Equal(t, "The web layer.", got.Text)
	})
	t.Run("UnknownPathIsNil", func(t *testing.T) {
		assert.Nil(t, d.Get("api"))
	})
	t.Run("LookupIsExactNotPrefix", func(t *testing.T) {
		assert.Nil(t, d.Get("we"))
		assert.Nil(t, d.Get("web/"))
	})
}

func TestDescriptorStore_All(t *testing.T) {
	t.Run("EmptyStore", func(t *testing.T) {
		assert.Empty(t, newDescriptors().All())
	})
	t.Run("OrderedByPath", func(t *testing.T) {
		d := newDescriptors()
		for _, p := range []string{"web", "a/b.go", "a", "a/b.go:Run"} {
			d.put(&Descriptor{Path: p})
		}
		var paths []string
		for _, desc := range d.All() {
			paths = append(paths, desc.Path)
		}
		assert.Equal(t, []string{"a", "a/b.go", "a/b.go:Run", "web"}, paths)
	})
}

func TestDescriptorStore_put(t *testing.T) {
	t.Run("StoresAndMarksDirty", func(t *testing.T) {
		d := newDescriptors()
		d.put(&Descriptor{Path: "web", Text: "one"})
		assert.True(t, d.dirty)
		assert.Equal(t, "one", d.Get("web").Text)
	})
	t.Run("ReplacesAnExistingEntry", func(t *testing.T) {
		d := newDescriptors()
		d.put(&Descriptor{Path: "web", Text: "one"})
		d.put(&Descriptor{Path: "web", Text: "two"})
		assert.Len(t, d.All(), 1)
		assert.Equal(t, "two", d.Get("web").Text)
	})
}

func TestDescriptorStore_remove(t *testing.T) {
	t.Run("DeletesOnlyThatEntry", func(t *testing.T) {
		d := newDescriptors()
		d.put(&Descriptor{Path: "web"})
		d.put(&Descriptor{Path: "web/serve.go"})
		d.dirty = false
		d.remove("web")
		assert.Nil(t, d.Get("web"))
		assert.NotNil(t, d.Get("web/serve.go"), "remove is not recursive")
		assert.True(t, d.dirty)
	})
	t.Run("UnknownPathLeavesTheStoreClean", func(t *testing.T) {
		d := newDescriptors()
		d.remove("nope")
		assert.False(t, d.dirty)
	})
}

func TestUnderPath(t *testing.T) {
	tests := []struct {
		name      string
		key, path string
		want      bool
	}{
		{"SamePath", "web", "web", true},
		{"FileBelowFolder", "web/serve.go", "web", true},
		{"SymbolOfFile", "web/serve.go:Serve", "web/serve.go", true},
		{"DeeperFolder", "a/b/c", "a", true},
		{"SiblingWithSharedPrefix", "website", "web", false},
		{"Parent", "web", "web/serve.go", false},
		{"Unrelated", "api", "web", false},
		{"SymbolSharingAPrefix", "web/serve.go:Serve", "web/serve", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, underPath(tt.key, tt.path))
		})
	}
}

func TestDescriptorStore_rekey(t *testing.T) {
	newStore := func() *descriptorStore {
		d := newDescriptors()
		for _, p := range []string{"web", "web/serve.go", "web/serve.go:Serve", "website", "api"} {
			d.put(&Descriptor{Path: p})
		}
		d.dirty = false
		return d
	}
	t.Run("MovesTheFolderAndEverythingUnderIt", func(t *testing.T) {
		d := newStore()
		d.rekey("web", "site")
		var paths []string
		for _, desc := range d.All() {
			paths = append(paths, desc.Path)
		}
		assert.Equal(t, []string{"api", "site", "site/serve.go", "site/serve.go:Serve", "website"}, paths)
		assert.True(t, d.dirty)
		assert.Equal(t, "site/serve.go", d.Get("site/serve.go").Path, "the key and the descriptor agree")
	})
	t.Run("MovesAFileAndItsSymbols", func(t *testing.T) {
		d := newStore()
		d.rekey("web/serve.go", "web/handler.go")
		assert.NotNil(t, d.Get("web/handler.go"))
		assert.NotNil(t, d.Get("web/handler.go:Serve"))
		assert.Nil(t, d.Get("web/serve.go"))
		assert.NotNil(t, d.Get("web"))
	})
	t.Run("NothingToMoveStaysClean", func(t *testing.T) {
		d := newStore()
		d.rekey("db", "store")
		assert.False(t, d.dirty)
		assert.Len(t, d.All(), 5)
	})
}

func TestDescriptorStore_drop(t *testing.T) {
	d := newDescriptors()
	for _, p := range []string{"web", "web/serve.go", "web/serve.go:Serve", "website", "api"} {
		d.put(&Descriptor{Path: p})
	}
	d.dirty = false

	t.Run("RemovesThePathAndEverythingUnderIt", func(t *testing.T) {
		d.drop("web")
		var paths []string
		for _, desc := range d.All() {
			paths = append(paths, desc.Path)
		}
		assert.Equal(t, []string{"api", "website"}, paths)
		assert.True(t, d.dirty)
	})
	t.Run("UnknownPathChangesNothing", func(t *testing.T) {
		d.dirty = false
		d.drop("nope")
		assert.False(t, d.dirty)
		assert.Len(t, d.All(), 2)
	})
}

func TestNormalizePath(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"AlreadyClean", "core/agent", "core/agent"},
		{"LeadingDotSlash", "./core/agent/run.go", "core/agent/run.go"},
		{"TrailingSlash", "core/agent/", "core/agent"},
		{"OSSeparators", filepath.Join("core", "agent", "run.go"), "core/agent/run.go"},
		{"DoubleSlashesAndDots", "core//agent/./run.go", "core/agent/run.go"},
		{"ParentSegmentsCollapse", "core/../web", "web"},
		{"Root", ".", "."},
		{"EmptyIsRoot", "", "."},
		{"SymbolRefKeepsItsName", "./core/agent/run.go:Run", "core/agent/run.go:Run"},
		{"BareSymbolName", "Run", "Run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, normalizePath(tt.in))
		})
	}
}

func TestHashBytes(t *testing.T) {
	t.Run("Deterministic", func(t *testing.T) {
		assert.Equal(t, hashBytes([]byte("abc")), hashBytes([]byte("abc")))
	})
	t.Run("DifferentInputsDiffer", func(t *testing.T) {
		assert.NotEqual(t, hashBytes([]byte("abc")), hashBytes([]byte("abd")))
	})
	t.Run("ShortHexOfFixedLength", func(t *testing.T) {
		assert.Regexp(t, `^[0-9a-f]{16}$`, hashBytes(nil))
		assert.Regexp(t, `^[0-9a-f]{16}$`, hashBytes(bytes.Repeat([]byte("x"), 10000)))
	})
}

func TestLoadDescriptors(t *testing.T) {
	t.Run("MissingFileIsAnEmptyStore", func(t *testing.T) {
		d, err := loadDescriptors(t.Context(), newLayout(t, newStore(t)))
		require.NoError(t, err)
		assert.Empty(t, d.All())
	})
	t.Run("ReadsWhatSaveDescriptorsWrote", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "web", "The web layer.", DescriptorOptions{})
		require.NoError(t, err)
		require.NoError(t, database.SaveDescriptors(t.Context()))

		d, err := loadDescriptors(t.Context(), database.Layout)
		require.NoError(t, err)
		got := d.Get("web")
		require.NotNil(t, got)
		assert.Equal(t, "The web layer.", got.Text)
		assert.Equal(t, model.KindDir, got.Kind)
		assert.False(t, d.dirty)
	})
	t.Run("CorruptFileIsAnError", func(t *testing.T) {
		layout := newLayout(t, newStore(t))
		writeStore(t, layout.Store, map[string]string{layout.Descriptors(): "not gob data"})
		_, err := loadDescriptors(t.Context(), layout)
		assert.ErrorContains(t, err, "failed to decode descriptors")
	})
}

func TestDB_descs(t *testing.T) {
	t.Run("LoadsOnceAndReturnsTheSameStore", func(t *testing.T) {
		database := descriptorFixture(t)
		first, err := database.descs(t.Context())
		require.NoError(t, err)
		second, err := database.descs(t.Context())
		require.NoError(t, err)
		assert.Same(t, first, second)
	})
	t.Run("LoadErrorIsReturned", func(t *testing.T) {
		database := descriptorFixture(t)
		require.NoError(t, os.WriteFile(database.Layout.Descriptors(), []byte("garbage"), 0o644))
		database.descriptors = nil
		_, err := database.descs(t.Context())
		assert.Error(t, err)
	})
}

func TestDB_SaveDescriptors(t *testing.T) {
	t.Run("NothingLoadedWritesNothing", func(t *testing.T) {
		database := descriptorFixture(t)
		database.descriptors = nil
		require.NoError(t, database.SaveDescriptors(t.Context()))
		assert.NoFileExists(t, database.Layout.Descriptors())
	})
	t.Run("CleanStoreWritesNothing", func(t *testing.T) {
		database := descriptorFixture(t)
		_, err := database.descs(t.Context())
		require.NoError(t, err)
		require.NoError(t, database.SaveDescriptors(t.Context()))
		assert.NoFileExists(t, database.Layout.Descriptors())
	})
	t.Run("DirtyStoreIsWrittenAndBecomesClean", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "web", "The web layer.", DescriptorOptions{})
		require.NoError(t, err)
		require.True(t, database.descriptors.dirty)

		require.NoError(t, database.SaveDescriptors(t.Context()))
		assert.FileExists(t, database.Layout.Descriptors())
		assert.False(t, database.descriptors.dirty)
	})
}

func TestAddAncestorDirs(t *testing.T) {
	tests := []struct {
		name string
		file string
		want map[string]bool
	}{
		{"NestedFile", "a/b/c/d.go", map[string]bool{"a": true, "a/b": true, "a/b/c": true}},
		{"TopLevelFileHasNoAncestors", "d.go", map[string]bool{}},
		{"OneLevel", "a/d.go", map[string]bool{"a": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dirs := map[string]bool{}
			addAncestorDirs(dirs, tt.file)
			assert.Equal(t, tt.want, dirs)
		})
	}
	t.Run("AccumulatesAcrossFiles", func(t *testing.T) {
		dirs := map[string]bool{}
		addAncestorDirs(dirs, "a/b/x.go")
		addAncestorDirs(dirs, "a/c/y.go")
		assert.Equal(t, map[string]bool{"a": true, "a/b": true, "a/c": true}, dirs)
	})
}

func TestWantsKind(t *testing.T) {
	tests := []struct {
		name  string
		kinds []string
		kind  string
		want  bool
	}{
		{"NoFilterWantsEverything", nil, model.KindFile, true},
		{"ListedKind", []string{model.KindFile, model.KindDir}, model.KindDir, true},
		{"UnlistedKind", []string{model.KindFile}, model.KindDir, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, wantsKind(model.DescriptorFilter{Kinds: tt.kinds}, tt.kind))
		})
	}
}

func TestWantsStatus(t *testing.T) {
	tests := []struct {
		name     string
		statuses []string
		status   string
		want     bool
	}{
		{"NoFilterWantsEverything", nil, model.StatusOK, true},
		{"ListedStatus", []string{model.StatusMissing, model.StatusStale}, model.StatusStale, true},
		{"UnlistedStatus", []string{model.StatusMissing}, model.StatusOK, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, wantsStatus(model.DescriptorFilter{Statuses: tt.statuses}, tt.status))
		})
	}
}

func TestDB_fingerprint(t *testing.T) {
	database := descriptorFixture(t)

	t.Run("MissingPathIsEmpty", func(t *testing.T) {
		assert.Empty(t, database.fingerprint(t.Context(), "nope.go"))
	})
	t.Run("FileFollowsItsContent", func(t *testing.T) {
		before := database.fingerprint(t.Context(), "web/serve.go")
		require.NotEmpty(t, before)
		assert.Equal(t, before, database.fingerprint(t.Context(), "web/serve.go"))
		require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Serve() { println() }\n"), 0o644))
		assert.NotEqual(t, before, database.fingerprint(t.Context(), "web/serve.go"))
	})
	t.Run("FolderFollowsItsEntriesNotTheirContent", func(t *testing.T) {
		before := database.fingerprint(t.Context(), "web")
		require.NotEmpty(t, before)
		require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Other() {}\n"), 0o644))
		assert.Equal(t, before, database.fingerprint(t.Context(), "web"))
		require.NoError(t, os.WriteFile("web/extra.go", []byte("package web\n"), 0o644))
		assert.NotEqual(t, before, database.fingerprint(t.Context(), "web"))
	})
}

func TestDB_dirEntries(t *testing.T) {
	database := descriptorFixture(t)
	require.NoError(t, os.MkdirAll("proj/node_modules", 0o755))
	require.NoError(t, os.MkdirAll("proj/sub", 0o755))
	require.NoError(t, os.MkdirAll("proj/.hidden", 0o755))
	require.NoError(t, os.WriteFile("proj/a.go", []byte("package p"), 0o644))
	require.NoError(t, os.WriteFile("proj/.dotfile", []byte("x"), 0o644))

	t.Run("ListsFilesAndSlashSuffixedFolders", func(t *testing.T) {
		assert.ElementsMatch(t, []string{"a.go", "sub/"}, database.dirEntries(t.Context(), "proj"))
	})
	t.Run("SkipsNoiseDirectoriesAndDotfiles", func(t *testing.T) {
		got := database.dirEntries(t.Context(), "proj")
		assert.NotContains(t, got, "node_modules/")
		assert.NotContains(t, got, ".hidden/")
		assert.NotContains(t, got, ".dotfile")
	})
	t.Run("MissingFolderIsNil", func(t *testing.T) {
		assert.Nil(t, database.dirEntries(t.Context(), "nope"))
	})
}

func TestDB_kindOfPath(t *testing.T) {
	database := descriptorFixture(t)
	tests := []struct {
		name, path, hint, want string
	}{
		{"SymbolRefIsAFunction", "web/serve.go:Serve", "", model.KindFunc},
		{"SymbolRefWithTypeHint", "web/serve.go:Box", model.KindType, model.KindType},
		{"SymbolRefIgnoresADirHint", "web/serve.go:Serve", model.KindDir, model.KindFunc},
		{"ExistingFolder", "web", "", model.KindDir},
		{"ExistingFile", "web/serve.go", "", model.KindFile},
		{"DiskBeatsTheHint", "web", model.KindFile, model.KindDir},
		{"PlannedPathWithDirHint", "future", model.KindDir, model.KindDir},
		{"PlannedPathWithFileHint", "future", model.KindFile, model.KindFile},
		{"PlannedPathWithoutExtensionIsAFolder", "cmd/tool", "", model.KindDir},
		{"PlannedPathWithExtensionIsAFile", "cmd/tool.go", "", model.KindFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, database.kindOfPath(t.Context(), tt.path, tt.hint))
		})
	}
}

func TestDB_resolveDescriptorRef(t *testing.T) {
	database := descriptorFixture(t)

	t.Run("BareSymbolBecomesFileColonName", func(t *testing.T) {
		got, err := database.resolveDescriptorRef(t.Context(), "helper", "")
		require.NoError(t, err)
		assert.Equal(t, "core/agent/run.go:helper", got)
	})
	t.Run("PathsAreReturnedAsTheyCame", func(t *testing.T) {
		for _, ref := range []string{"web", "web/serve.go", "web/serve.go:Serve", "./web", "pkg.name"} {
			got, err := database.resolveDescriptorRef(t.Context(), ref, "")
			require.NoError(t, err)
			assert.Equal(t, ref, got)
		}
	})
	t.Run("DirOrFileHintSkipsSymbolLookup", func(t *testing.T) {
		got, err := database.resolveDescriptorRef(t.Context(), "helper", model.KindDir)
		require.NoError(t, err)
		assert.Equal(t, "helper", got)
	})
	t.Run("AnExistingPathBeatsASymbolOfTheSameName", func(t *testing.T) {
		require.NoError(t, os.MkdirAll("helper", 0o755))
		got, err := database.resolveDescriptorRef(t.Context(), "helper", "")
		require.NoError(t, err)
		assert.Equal(t, "helper", got)
	})
	t.Run("AStoredDescriptorBeatsASymbolOfTheSameName", func(t *testing.T) {
		store, err := database.descs(t.Context())
		require.NoError(t, err)
		store.put(&Descriptor{Path: "Serve", Kind: model.KindDir, Planned: true})
		got, err := database.resolveDescriptorRef(t.Context(), "Serve", "")
		require.NoError(t, err)
		assert.Equal(t, "Serve", got)
	})
	t.Run("UnknownNameIsReturnedUnchanged", func(t *testing.T) {
		got, err := database.resolveDescriptorRef(t.Context(), "cmd", "")
		require.NoError(t, err)
		assert.Equal(t, "cmd", got)
	})
	t.Run("AmbiguousNameIsRefused", func(t *testing.T) {
		require.NoError(t, os.WriteFile("web/other.go", []byte("package web\n\nfunc Dup() {}\n"), 0o644))
		require.NoError(t, os.WriteFile("web/dup.go", []byte("package web\n\nfunc Dup() {}\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "web/other.go"))
		require.NoError(t, database.parseFile(t.Context(), "web/dup.go"))
		_, err := database.resolveDescriptorRef(t.Context(), "Dup", "")
		var ambiguous *model.AmbiguousError
		assert.ErrorAs(t, err, &ambiguous)
	})
}

func TestDB_DeleteDescriptor(t *testing.T) {
	t.Run("RemovesTheEntryAndEverythingUnderIt", func(t *testing.T) {
		database := descriptorFixture(t)
		for _, p := range []string{"web", "web/serve.go"} {
			_, _, err := database.UpdateDescriptor(t.Context(), p, "Text for "+p, DescriptorOptions{})
			require.NoError(t, err)
		}
		n, err := database.DeleteDescriptor(t.Context(), "web")
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		store, err := database.descs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, store.All())
	})
	t.Run("NothingStoredDeletesNothing", func(t *testing.T) {
		database := descriptorFixture(t)
		n, err := database.DeleteDescriptor(t.Context(), "web")
		require.NoError(t, err)
		assert.Zero(t, n)
	})
	t.Run("ADocCommentIsLeftAlone", func(t *testing.T) {
		database := descriptorFixture(t)
		n, err := database.DeleteDescriptor(t.Context(), "core/agent/run.go:Run")
		require.NoError(t, err)
		assert.Zero(t, n)
		src, err := os.ReadFile("core/agent/run.go")
		require.NoError(t, err)
		assert.Contains(t, string(src), "// Run drives one turn.")
	})
	t.Run("AmbiguousBareNameIsRefused", func(t *testing.T) {
		database := descriptorFixture(t)
		require.NoError(t, os.WriteFile("web/dup.go", []byte("package web\n\nfunc Serve() {}\n"), 0o644))
		require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Serve() {}\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "web/dup.go"))
		require.NoError(t, database.parseFile(t.Context(), "web/serve.go"))
		require.NoError(t, os.WriteFile("core/agent/serve.go", []byte("package agent\n\nfunc Serve() {}\n"), 0o644))
		require.NoError(t, database.parseFile(t.Context(), "core/agent/serve.go"))
		_, err := database.DeleteDescriptor(t.Context(), "Serve")
		assert.Error(t, err)
	})
}

func TestDB_dropDescriptors(t *testing.T) {
	t.Run("ForgetsThePathAndWhatIsUnderIt", func(t *testing.T) {
		database := descriptorFixture(t)
		_, _, err := database.UpdateDescriptor(t.Context(), "web", "The web layer.", DescriptorOptions{})
		require.NoError(t, err)
		_, _, err = database.UpdateDescriptor(t.Context(), "web/serve.go", "Serves.", DescriptorOptions{})
		require.NoError(t, err)
		database.dropDescriptors(t.Context(), "./web")
		store, err := database.descs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, store.All())
	})
	t.Run("UnreadableStoreIsIgnored", func(t *testing.T) {
		database := descriptorFixture(t)
		require.NoError(t, os.WriteFile(database.Layout.Descriptors(), []byte("garbage"), 0o644))
		database.descriptors = nil
		assert.NotPanics(t, func() { database.dropDescriptors(t.Context(), "web") })
	})
}

func TestDB_graphNoiseFile(t *testing.T) {
	database := descriptorFixture(t)
	tests := []struct {
		name string
		file string
		want bool
	}{
		{"OrdinarySource", "core/agent/run.go", false},
		{"Readme", "README.md", false},
		{"UnderANoiseDirectory", "node_modules/pkg/index.js", true},
		{"UnderADotDirectory", ".github/workflows/ci.yml", true},
		{"Dotfile", "web/.env", true},
		{"Image", "web/logo.png", true},
		{"UppercaseImageExtension", "web/LOGO.PNG", true},
		{"LockFile", "package-lock.json", true},
		{"Minified", "web/app.min.js", true},
		{"GeneratedTempl", "web/page_templ.go", true},
		{"GeneratedProtobuf", "api/x.pb.go", true},
		{"ModelWeights", "models/m.gguf", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, database.graphNoiseFile(t.Context(), tt.file))
		})
	}
	t.Run("HugeFile", func(t *testing.T) {
		require.NoError(t, os.WriteFile("big.txt", bytes.Repeat([]byte("x"), maxDescribableSize+1), 0o644))
		assert.True(t, database.graphNoiseFile(t.Context(), "big.txt"))
		require.NoError(t, os.WriteFile("small.txt", []byte("x"), 0o644))
		assert.False(t, database.graphNoiseFile(t.Context(), "small.txt"))
	})
}

func TestDB_Describable(t *testing.T) {
	t.Run("project files are describable, binaries and ignored folders are not", func(t *testing.T) {
		database := descriptorFixture(t)
		assert.True(t, database.Describable(t.Context(), "README.md"))
		assert.True(t, database.Describable(t.Context(), "core/agent/run.go"))
		assert.False(t, database.Describable(t.Context(), "assets/logo.png"))
		assert.False(t, database.Describable(t.Context(), "node_modules/x/index.js"))
		assert.True(t, database.Describable(t.Context(), filepath.Join("web", "serve.go")), "OS separators are accepted")
	})
}

// descriptorFixture is a small project in the process's cwd, indexed, with
// its miner files in .coder/ so every test also exercises a Layout with a
// folder.
func descriptorFixture(t *testing.T) *DB {
	t.Helper()
	t.Chdir(t.TempDir())
	database := cwdDB(t, ".coder")

	require.NoError(t, os.MkdirAll("core/agent", 0o755))
	require.NoError(t, os.MkdirAll("web", 0o755))
	require.NoError(t, os.WriteFile("core/agent/run.go", []byte("package agent\n\n// Run drives one turn.\n// It plans and acts.\nfunc Run() { helper() }\n\nfunc helper() {}\n"), 0o644))
	require.NoError(t, os.WriteFile("web/serve.go", []byte("package web\n\nfunc Serve() {}\n"), 0o644))
	require.NoError(t, os.WriteFile("tool.py", []byte("def go():\n    pass\n"), 0o644))
	require.NoError(t, os.WriteFile("README.md", []byte("# demo\n"), 0o644))

	require.NoError(t, database.Index(t.Context(), "."))
	require.NoError(t, database.SaveIndex(t.Context()))
	return database
}

// FuzzLoadDescriptors reads an arbitrary descriptors file: it may be refused,
// never panic.
func FuzzLoadDescriptors(f *testing.F) {
	var buf bytes.Buffer
	require.NoError(f, gob.NewEncoder(&buf).Encode([]*Descriptor{{Path: "core", Text: "Core."}}))
	f.Add(buf.Bytes())
	f.Add([]byte{})
	f.Add([]byte("not gob"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		l := newLayout(t, newStore(t))
		writeStore(t, l.Store, map[string]string{l.Descriptors(): string(raw)})
		d, err := loadDescriptors(t.Context(), l)
		if err != nil {
			return
		}
		d.All()
	})
}

func TestStorePath(t *testing.T) {
	t.Run("the descriptor root is the store root", func(t *testing.T) {
		assert.Equal(t, "", storePath("."))
	})
	t.Run("a path is cleaned into a store path", func(t *testing.T) {
		assert.Equal(t, "core/agent", storePath("./core/agent/"))
	})
	t.Run("a path that leaves the store stays as it is and finds nothing", func(t *testing.T) {
		assert.Equal(t, "../x", storePath("../x"))
	})
}
