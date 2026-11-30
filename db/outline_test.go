package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_ListSymbol(t *testing.T) {
	t.Run("top-level symbols in file order with their first doc line", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		path := filepath.Join(tempDir, "handler.go")
		src := `package pkg

// Helper does the thing.
func Helper() {
	var a = 1
	_ = a
}

type Config struct {
	Name string
}
`
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: src}))

		entries := database.ListSymbol(t.Context(), path)
		require.Len(t, entries, 2, "top-level symbols only -- Config's Name field is not one")

		assert.Equal(t, "func", entries[0].Type)
		assert.Equal(t, "Helper", entries[0].Name)
		assert.Equal(t, "Helper does the thing.", entries[0].DocComment)

		assert.Equal(t, "type", entries[1].Type)
		assert.Equal(t, "Config", entries[1].Name)
		assert.Equal(t, "", entries[1].DocComment)
	})

	t.Run("UnknownFile", func(t *testing.T) {
		database, _ := setupTestDB(t)
		assert.Empty(t, database.ListSymbol(t.Context(), "does/not/exist.go"))
	})
	// A file parsed from an OS-native path (backslashes on Windows) must be
	// recorded and found by its slash form -- the form `list`, `query file` and
	// every caller of `query outline` use -- and by the native form too.
	t.Run("FindsAFileByItsSlashPathWhateverTheOSSeparator", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pkg", "file.go"), []byte("package pkg\n\nfunc Documented() {}\n"), 0644))

		database := dbOn(t, folderStore(t, dir))
		require.NoError(t, database.Index(t.Context(), ""))

		assert.Len(t, database.ListSymbol(t.Context(), "pkg/file.go"), 1, "the slash form must be found")
		assert.Len(t, database.ListSymbol(t.Context(), filepath.Join("pkg", "file.go")), 1, "the native form must still be found")
		assert.Contains(t, database.ListName(t.Context(), "indexed"), "pkg/file.go", "the indexed set must use slash paths, like the file set")
	})
	// TestDB_RootDir_OutlineReadsDocCommentsFromRootDir proves Outline's doc-
	// comment read (see Outline's own doc comment on why a wrong cwd degrades
	// gracefully rather than erroring -- this pins that it doesn't have to
	// degrade at all once RootDir is set) resolves against RootDir.
	t.Run("ReadsDocCommentsFromRootDir", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0755))
		src := "package pkg\n\n// Documented does the thing.\nfunc Documented() {}\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pkg", "file.go"), []byte(src), 0644))

		database := dbOn(t, folderStore(t, dir))
		require.NoError(t, database.parseFile(t.Context(), filepath.Join("pkg", "file.go")))

		entries := database.ListSymbol(t.Context(), filepath.Join("pkg", "file.go"))
		require.Len(t, entries, 1)
		assert.Equal(t, "Documented does the thing.", entries[0].DocComment)
	})
}

func TestFirstDocLine(t *testing.T) {
	lines := []string{"package p", "//", "// First real line.", "// Second.", "func F() {}", "/**", " * Block first.", " */"}
	tests := []struct {
		name       string
		start, end int
		want       string
	}{
		{"SkipsEmptyMarkerLines", 2, 4, "First real line."},
		{"SingleLine", 4, 4, "Second."},
		{"BlockComment", 6, 8, "Block first."},
		{"OnlyEmptyLines", 2, 2, ""},
		{"NoComment", 0, 0, ""},
		{"BeyondTheFile", 99, 100, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, firstDocLine(lines, tt.start, tt.end))
		})
	}
	t.Run("NoLines", func(t *testing.T) {
		assert.Empty(t, firstDocLine(nil, 1, 2))
	})
}
