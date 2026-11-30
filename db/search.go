package db

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// SearchResult is one matching line, with the lines around it when asked
// for.
type SearchResult struct {
	FilePath      string
	LineNumber    int
	Content       string
	ContextBefore []string `json:",omitempty"`
	ContextAfter  []string `json:",omitempty"`
}

// SearchOptions configures Search. The zero value is a plain,
// case-sensitive literal substring search -- the historical behavior of
// Search, kept as the fast path since it doesn't need to compile or run a
// regexp per file.
type SearchOptions struct {
	Regex        bool // treat query as a regular expression instead of a literal string
	IgnoreCase   bool
	WholeWord    bool // wrap the pattern in \b...\b
	ContextLines int  // lines of context to include before/after each match
}

// Search searches the text of every indexed file (and the unparsed files
// beside them) for query, with regex, case-insensitivity, whole-word
// matching, and grep-style context lines. Plain literal searches (the zero
// SearchOptions) take the original byte-scanning fast path; anything else
// compiles query (or, for a literal query, its escaped form) into a regexp
// and matches line by line, which is what makes context lines possible.
func (db *DB) Search(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	if query == "" {
		return nil, nil
	}
	if !opts.Regex && !opts.IgnoreCase && !opts.WholeWord && opts.ContextLines == 0 {
		return db.searchLiteral(ctx, query), nil
	}
	return db.searchRegex(ctx, query, opts)
}

// searchLiteral is the fast path of Search: a case-sensitive
// substring match without context lines.
func (db *DB) searchLiteral(ctx context.Context, query string) []SearchResult {
	queryBytes := []byte(query)
	filePaths := db.candidateFiles(ctx)

	numWorkers := runtime.NumCPU()
	if numWorkers > len(filePaths) {
		numWorkers = len(filePaths)
	}
	if numWorkers < 1 {
		numWorkers = 1
	}

	workChan := make(chan string, len(filePaths))
	for _, p := range filePaths {
		workChan <- p
	}
	close(workChan)

	var wg sync.WaitGroup
	var resultsMutex sync.Mutex
	var results []SearchResult

	worker := func() {
		defer wg.Done()
		for path := range workChan {
			data, err := db.Layout.Store.Read(ctx, path)
			if err != nil || isBinary(data) {
				continue
			}

			offset := 0
			// Use bytes.Index which is highly optimized using SIMD in Go
			for {
				idx := bytes.Index(data[offset:], queryBytes)
				if idx == -1 {
					break
				}

				absIdx := offset + idx

				// Rapidly calculate line number
				lineNum := bytes.Count(data[:absIdx], []byte("\n")) + 1

				// Extract snippet
				startLine := bytes.LastIndex(data[:absIdx], []byte("\n")) + 1
				endLine := bytes.Index(data[absIdx:], []byte("\n"))
				if endLine == -1 {
					endLine = len(data)
				} else {
					endLine = absIdx + endLine
				}

				snippet := string(data[startLine:endLine])

				resultsMutex.Lock()
				results = append(results, SearchResult{
					FilePath:   path,
					LineNumber: lineNum,
					Content:    strings.TrimSpace(snippet),
				})
				resultsMutex.Unlock()

				offset = absIdx + len(queryBytes)
			}
		}
	}

	wg.Add(numWorkers)
	for i := 0; i < numWorkers; i++ {
		go worker()
	}
	wg.Wait()

	return results
}

// searchRegex is Search for everything but a plain literal: the
// query (escaped unless it is a regexp) is compiled once and matched line by
// line.
func (db *DB) searchRegex(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	pattern := query
	if !opts.Regex {
		pattern = regexp.QuoteMeta(query)
	}
	if opts.WholeWord {
		pattern = `\b(?:` + pattern + `)\b`
	}
	if opts.IgnoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid search pattern %q: %w", query, err)
	}

	filePaths := db.candidateFiles(ctx)

	numWorkers := runtime.NumCPU()
	if numWorkers > len(filePaths) {
		numWorkers = len(filePaths)
	}
	if numWorkers < 1 {
		numWorkers = 1
	}

	workChan := make(chan string, len(filePaths))
	for _, p := range filePaths {
		workChan <- p
	}
	close(workChan)

	var wg sync.WaitGroup
	var resultsMutex sync.Mutex
	var results []SearchResult

	worker := func() {
		defer wg.Done()
		for path := range workChan {
			data, err := db.Layout.Store.Read(ctx, path)
			if err != nil || isBinary(data) {
				continue
			}
			lines := strings.Split(string(data), "\n")
			for i, line := range lines {
				if !re.MatchString(line) {
					continue
				}
				res := SearchResult{
					FilePath:   path,
					LineNumber: i + 1,
					Content:    strings.TrimSpace(line),
				}
				if opts.ContextLines > 0 {
					res.ContextBefore = contextSlice(lines, i-opts.ContextLines, i)
					res.ContextAfter = contextSlice(lines, i+1, i+1+opts.ContextLines)
				}
				resultsMutex.Lock()
				results = append(results, res)
				resultsMutex.Unlock()
			}
		}
	}

	wg.Add(numWorkers)
	for i := 0; i < numWorkers; i++ {
		go worker()
	}
	wg.Wait()

	// The regex path is used interactively (agents reading results, --json
	// output), so make the order deterministic instead of racing goroutines.
	sort.Slice(results, func(i, j int) bool {
		if results[i].FilePath != results[j].FilePath {
			return results[i].FilePath < results[j].FilePath
		}
		return results[i].LineNumber < results[j].LineNumber
	})

	return results, nil
}

// contextSlice returns lines[max(from,0):min(to,len(lines))], trimmed, or
// nil if the resulting range is empty.
func contextSlice(lines []string, from, to int) []string {
	if from < 0 {
		from = 0
	}
	if to > len(lines) {
		to = len(lines)
	}
	if from >= to {
		return nil
	}
	out := make([]string, 0, to-from)
	for _, l := range lines[from:to] {
		out = append(out, strings.TrimSuffix(l, "\r"))
	}
	return out
}

// binarySniffBytes is how much of a file is examined to decide whether it is
// text. A NUL in the first few hundred bytes is what every other tool uses,
// and it is enough: the point is to keep a font, a compiled binary or an
// image out of a grep result, not to classify files correctly.
const binarySniffBytes = 512

// isBinary reports whether data looks like something a text search has no
// business reporting matches in.
//
// It exists because search now covers every file on disk rather than only the
// parsed ones -- which is what makes a README findable, and would also make a
// .woff2 findable if nothing stopped it.
func isBinary(data []byte) bool {
	limit := len(data)
	if limit > binarySniffBytes {
		limit = binarySniffBytes
	}
	for i := 0; i < limit; i++ {
		if data[i] == 0 {
			return true
		}
	}
	return false
}
