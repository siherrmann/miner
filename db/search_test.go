package db

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func BenchmarkDB_searchLiteral(b *testing.B) {
	dir := b.TempDir()
	for i := 0; i < 200; i++ {
		src := fmt.Sprintf("package p%d\n\ntype T struct{}\n\nfunc (t *T) Run%d() int {\n\treturn %d\n}\n", i, i, i)
		require.NoError(b, os.MkdirAll(filepath.Join(dir, fmt.Sprintf("p%d", i)), 0o755))
		require.NoError(b, os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%d", i), "t.go"), []byte(src), 0o644))
	}
	database := dbOn(b, folderStore(b, dir))
	require.NoError(b, database.Index(b.Context(), ""))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = database.searchLiteral(b.Context(), "func (t *T)")
	}
}

func TestDB_Search(t *testing.T) {
	t.Run("Regex", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "test.go")
		content := "package main\nfunc FetchUser() {}\nfunc FetchOrder() {}\nfunc SaveUser() {}"
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content}))

		results, err := database.Search(t.Context(), `Fetch\w+`, SearchOptions{Regex: true})
		require.NoError(t, err)
		require.Len(t, results, 2)
	})
	t.Run("IgnoreCase", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "test.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\n// TODO fix this\nfunc main() {}"}))

		results, err := database.Search(t.Context(), "todo", SearchOptions{IgnoreCase: true})
		require.NoError(t, err)
		require.Len(t, results, 1)

		results, err = database.Search(t.Context(), "todo", SearchOptions{})
		require.NoError(t, err)
		require.Empty(t, results, "without IgnoreCase this shouldn't match TODO")
	})
	t.Run("WholeWord", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "test.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\nfunc cat() {}\nfunc category() {}"}))

		results, err := database.Search(t.Context(), "cat", SearchOptions{WholeWord: true})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Contains(t, results[0].Content, "func cat()")
	})
	t.Run("Context", func(t *testing.T) {
		database, tempDir := setupTestDB(t)
		filePath := filepath.Join(tempDir, "test.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filePath, Content: "package main\nfunc main() {}\n// before\n// NEEDLE\n// after"}))

		results, err := database.Search(t.Context(), "NEEDLE", SearchOptions{ContextLines: 1})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, []string{"// before"}, results[0].ContextBefore)
		assert.Equal(t, []string{"// after"}, results[0].ContextAfter)
	})
	t.Run("InvalidRegex", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)

		_, err = database.Search(t.Context(), "(unclosed", SearchOptions{Regex: true})
		require.Error(t, err)
	})
}

func TestIsBinary(t *testing.T) {
	t.Run("NulMeansBinary", func(t *testing.T) {
		assert.True(t, isBinary([]byte("\x89PNG\x00\x0d\x0a")), "a NUL in the first bytes means binary")
	})
	t.Run("TextIsNotBinary", func(t *testing.T) {
		assert.False(t, isBinary([]byte("# A perfectly ordinary markdown file\n")), "text must not be classified as binary")
	})
	t.Run("EmptyIsNotBinary", func(t *testing.T) {
		assert.False(t, isBinary(nil), "an empty file is not binary")
	})
}

func searchFixture(t *testing.T) (*DB, string) {
	t.Helper()
	database, dir := setupTestDB(t)
	files := map[string]string{
		"a.go": "package p\n\nfunc Alpha() {\n\t// TODO fix\n\tAlpha()\n}\n",
		"b.go": "package p\n\nfunc Beta() {\n\ttodo := 1\n\t_ = todo\n}\n",
	}
	for name, src := range files {
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: filepath.Join(dir, name), Content: src}))
	}
	return database, dir
}

func TestDB_searchLiteral(t *testing.T) {
	database, dir := searchFixture(t)
	a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")

	byFile := func(results []SearchResult) map[string][]int {
		out := map[string][]int{}
		for _, r := range results {
			out[r.FilePath] = append(out[r.FilePath], r.LineNumber)
		}
		for _, lines := range out {
			sort.Ints(lines)
		}
		return out
	}

	t.Run("FindsEveryOccurrenceWithItsLine", func(t *testing.T) {
		got := byFile(database.searchLiteral(t.Context(), "Alpha"))
		assert.Equal(t, map[string][]int{a: {3, 5}}, got)
	})
	t.Run("ContentIsTheTrimmedLine", func(t *testing.T) {
		results := database.searchLiteral(t.Context(), "TODO")
		require.Len(t, results, 1)
		assert.Equal(t, "// TODO fix", results[0].Content)
		assert.Equal(t, 4, results[0].LineNumber)
	})
	t.Run("IsCaseSensitive", func(t *testing.T) {
		assert.Len(t, database.searchLiteral(t.Context(), "todo"), 2, "only b.go's two lines, not a.go's TODO")
		assert.Equal(t, map[string][]int{b: {4, 5}}, byFile(database.searchLiteral(t.Context(), "todo")))
	})
	t.Run("NoMatch", func(t *testing.T) {
		assert.Empty(t, database.searchLiteral(t.Context(), "zzz_nothing"))
	})
	t.Run("SeveralMatchesOnOneLine", func(t *testing.T) {
		path := filepath.Join(dir, "multi.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package p\n\nfunc Multi() string { return \"ab ab ab\" }\n"}))
		assert.Len(t, database.searchLiteral(t.Context(), "ab"), 3)
	})
	t.Run("MatchOnTheLastLineWithoutATrailingNewline", func(t *testing.T) {
		path := filepath.Join(dir, "tail.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package p\n\nfunc Tail() {}\n"}))
		require.NoError(t, os.WriteFile(path, []byte("package p\n\nfunc Tail() {} // needle"), 0644))
		results := database.searchLiteral(t.Context(), "needle")
		require.Len(t, results, 1)
		assert.Equal(t, 3, results[0].LineNumber)
		assert.Equal(t, "func Tail() {} // needle", results[0].Content)
	})
	t.Run("BinaryFilesAreSkipped", func(t *testing.T) {
		withIndex := loadedFromIndex(t, database)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.bin"), append([]byte("needle\x00needle"), 1, 2, 3), 0644))
		for _, r := range withIndex.searchLiteral(t.Context(), "needle") {
			assert.NotContains(t, r.FilePath, "blob.bin")
		}
	})
	t.Run("EmptyDatabaseFindsNothing", func(t *testing.T) {
		empty, err := New(nil)
		require.NoError(t, err)
		assert.Empty(t, empty.searchLiteral(t.Context(), "anything"))
	})
	t.Run("ResultsCarryNoContext", func(t *testing.T) {
		for _, r := range database.searchLiteral(t.Context(), "Alpha") {
			assert.Nil(t, r.ContextBefore)
			assert.Nil(t, r.ContextAfter)
		}
	})
	t.Run("finds code in this module", func(t *testing.T) {

		_, self, _, ok := runtime.Caller(0)
		require.True(t, ok)
		database := dbOn(t, folderStore(t, filepath.Dir(filepath.Dir(self))))
		require.NoError(t, database.Index(t.Context(), ""))

		results := database.searchLiteral(t.Context(), "func (db *DB) Search(ctx context.Context, query string")
		require.NotEmpty(t, results)

		found := false
		for _, res := range results {
			if res.FilePath == "db/search.go" {
				found = true
				break
			}
		}
		require.True(t, found, "Expected to find the Search function in search.go")

		// Search has to cover the whole project, not only the part a grammar could
		// parse. An index holds parsed files, so a search scoped to it cannot see a
		// README or a design document -- which is to say it cannot see the places a
		// project explains itself. Asked where something is discussed it answers
		// "nowhere", and that answer is indistinguishable from the truth.
		t.Run("CoversUnparsedFiles", func(t *testing.T) {
			root := t.TempDir()

			write := func(rel, content string) {
				full := filepath.Join(root, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
				require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
			}

			write("main.go", "package main\n\n// the widget is parsed\nfunc main() {}\n")
			write("ARCHITECTURE.md", "# Design\n\nThe widget is explained here.\n")
			write("logo.png", "\x89PNG\x00\x00\x00widget\x00")

			database := dbOn(t, folderStore(t, root))
			require.NoError(t, database.Index(t.Context(), ""))
			require.NoError(t, database.SaveIndex(t.Context()))

			var inGo, inMarkdown, inBinary bool
			for _, r := range database.searchLiteral(t.Context(), "widget") {
				switch {
				case strings.HasSuffix(r.FilePath, "main.go"):
					inGo = true
				case strings.HasSuffix(r.FilePath, "ARCHITECTURE.md"):
					inMarkdown = true
				case strings.HasSuffix(r.FilePath, "logo.png"):
					inBinary = true
				}
			}

			assert.True(t, inGo, "a parsed file should still be searched")
			assert.True(t, inMarkdown, "an unparsed text file must be searchable -- this is the whole point")
			assert.False(t, inBinary, "a binary file must not produce matches")
		})
	})
}

func TestDB_searchRegex(t *testing.T) {
	database, dir := searchFixture(t)
	a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")

	t.Run("RegexPatternMatchesLineByLineInOrder", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), `func \w+\(\)`, SearchOptions{Regex: true})
		require.NoError(t, err)
		require.Len(t, results, 2)
		assert.Equal(t, a, results[0].FilePath, "results are sorted by file then line")
		assert.Equal(t, 3, results[0].LineNumber)
		assert.Equal(t, b, results[1].FilePath)
	})
	t.Run("LiteralQueryIsEscaped", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "Alpha()", SearchOptions{IgnoreCase: true})
		require.NoError(t, err)
		assert.Len(t, results, 2, "the parentheses are literal, not a group")
	})
	t.Run("IgnoreCase", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "todo", SearchOptions{IgnoreCase: true})
		require.NoError(t, err)
		assert.Len(t, results, 3)
	})
	t.Run("WholeWordExcludesLongerIdentifiers", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "todo", SearchOptions{WholeWord: true})
		require.NoError(t, err)
		for _, r := range results {
			assert.Equal(t, b, r.FilePath)
		}
		assert.Len(t, results, 2)
		results, err = database.searchRegex(t.Context(), "Alph", SearchOptions{WholeWord: true})
		require.NoError(t, err)
		assert.Empty(t, results)
	})
	t.Run("ContextLinesSurroundEachMatch", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "TODO fix", SearchOptions{ContextLines: 1})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, []string{"func Alpha() {"}, results[0].ContextBefore)
		assert.Equal(t, []string{"\tAlpha()"}, results[0].ContextAfter)
	})
	t.Run("ContextIsClippedAtTheFileEdges", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "package p", SearchOptions{ContextLines: 5, Regex: true})
		require.NoError(t, err)
		require.NotEmpty(t, results)
		assert.Nil(t, results[0].ContextBefore, "nothing precedes line 1")
		assert.NotEmpty(t, results[0].ContextAfter)
	})
	t.Run("InvalidRegexIsAnError", func(t *testing.T) {
		_, err := database.searchRegex(t.Context(), "(", SearchOptions{Regex: true})
		assert.ErrorContains(t, err, "invalid search pattern")
	})
	t.Run("InvalidRegexTextIsFineWhenLiteral", func(t *testing.T) {
		_, err := database.searchRegex(t.Context(), "(", SearchOptions{IgnoreCase: true})
		assert.NoError(t, err)
	})
	t.Run("NoMatchIsEmptyNotAnError", func(t *testing.T) {
		results, err := database.searchRegex(t.Context(), "zzz_nothing", SearchOptions{Regex: true})
		require.NoError(t, err)
		assert.Empty(t, results)
	})
	t.Run("BinaryFilesAreSkippedLikeInTheLiteralPath", func(t *testing.T) {
		withIndex := loadedFromIndex(t, database)
		blob := filepath.Join(dir, "blob.bin")
		require.NoError(t, os.WriteFile(blob, append([]byte("needle\x00needle"), 1, 2, 3), 0644))
		results, err := withIndex.searchRegex(t.Context(), "needle", SearchOptions{IgnoreCase: true})
		require.NoError(t, err)
		for _, r := range results {
			if r.FilePath == blob {
				assert.Fail(t, "binary file reported by regex search", r.FilePath)
			}
		}
	})
}

func TestContextSlice(t *testing.T) {
	lines := []string{"l0", "l1", "l2\r", "l3"}
	tests := []struct {
		name     string
		from, to int
		want     []string
	}{
		{"MiddleRange", 1, 3, []string{"l1", "l2"}},
		{"CarriageReturnIsTrimmed", 2, 3, []string{"l2"}},
		{"NegativeFromIsClamped", -5, 2, []string{"l0", "l1"}},
		{"ToBeyondTheEndIsClamped", 2, 99, []string{"l2", "l3"}},
		{"WholeFile", -1, 99, []string{"l0", "l1", "l2", "l3"}},
		{"EmptyRange", 2, 2, nil},
		{"ReversedRange", 3, 1, nil},
		{"FromBeyondTheEnd", 10, 12, nil},
		{"BothNegative", -3, -1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, contextSlice(lines, tt.from, tt.to))
		})
	}
	t.Run("NoLines", func(t *testing.T) {
		assert.Nil(t, contextSlice(nil, 0, 3))
	})
}
