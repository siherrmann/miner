// Package search is the search verb of the command line, one command in
// four modes that writes nothing -- not into the usage log, not into the
// memory head:
//
//	search QUERY [--meaning]  BM25 and, with --vector-file, the vector search, fused (RRF k=60); the default mode
//	search QUERY --code       the text of the files of the symbol index, grep-style
//	search QUERY --file       files by name, extension or glob; needs no index
//	search --rows q.json      the curve selection of the configured signature for a question handed in as its token rows
//
// The miner runs no model: the question vector and the question's token rows
// come from outside, made by the embedder or the model the index's vectors
// and rows came from.
package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

const (
	// defaultLimit is how many matches a code or file search shows when
	// --limit is not given.
	defaultLimit = 40
	// defaultExcerpt is the characters of an atom the table shows (--excerpt
	// 0: all); the JSON always holds the whole atom.
	defaultExcerpt = 400
)

// long is the help text of search.
const long = "One search command, four modes. The miner runs no model, and searching writes nothing: no usage log, no memory head.\n\n" +
	"  search QUERY [--meaning]  BM25 and the vector search each rank the knowledge atoms, fused with equal weights (RRF k=60). No rule on the question, milliseconds.\n" +
	"                            The vector search needs the question vector: --vector-file (a JSON array of numbers, made by the embedder the index's vectors came from) and\n" +
	"                            --vector-sig (its signature, checked against the index). Without a vector the ranking is BM25 alone and the output says \"dense: off\".\n" +
	"                            Needs the retrieval index (the folder at level embed: `update folder PATH --level embed`, then `index`; the vectors come from the embedder:\n" +
	"                            `list vector --pending`, `create vector --from v.jsonl`).\n" +
	"  search QUERY --code       the files of the symbol index (everything the language definitions parse), literal by default; --regex, -i, --word, -C, --limit as in grep.\n" +
	"  search QUERY --file       files by name: a part of the path (readme), an extension (.md), or a glob (*.json, core/*/run.go); case-insensitive; every file the ignore\n" +
	"                            rules let through (.gitignore, .minerignore), binaries too; needs no index; --root, --limit.\n" +
	"  search --rows q.json      the curve selection: the atoms whose token rows lie closest to the question's, best first. The file holds what the model read out of the\n" +
	"                            question: {\"tokens\": [...], \"rows\": [...]}, len(tokens) rows of the width of the atoms' rows, the first token dropped, at most 768 tokens\n" +
	"                            (the end kept). Searches the cloud the index built for the configured signature (`update recall --sig`, then `list row --pending`,\n" +
	"                            `create row --from`, `create background --from`, then `index`); takes --k, no query.\n\n" +
	"Output: path:line, heading, text (cut to --excerpt characters), rank and score; -o json gives the whole atom, -o id the places (the atom's hash for --rows)."

// Resource is the search command.
func Resource(c *cli.CLI) []cli.Command {
	var (
		meaning, code, file          bool
		vectorFile, vectorSig, rows  string
		root                         string
		k, excerpt, around, limit    int
		regex, ignoreCase, wholeWord bool
		flags                        *pflag.FlagSet
	)
	return []cli.Command{
		{
			Verb: cli.Search, Key: "query", KeyOptional: true,
			Short: "Search the project: passages by sense (--meaning, the default), text in code (--code), files by name (--file) or by the curve selection (--rows)",
			Long:  long,
			Example: "  " + cli.Self + " search \"Wie lange ist die Kuendigungsfrist?\"                       # BM25 alone\n" +
				"  " + cli.Self + " search \"how is the KV cache sized\" --vector-file q.json --vector-sig eg2:embeddinggemma-2 --k 3 -o json\n" +
				"  " + cli.Self + " search \"func .*Handle\" --code --regex -C 2\n" +
				"  " + cli.Self + " search MaxSteps --code --word\n" +
				"  " + cli.Self + " search README --file\n" +
				"  " + cli.Self + " search .md --file --limit 100\n" +
				"  " + cli.Self + " search --rows question.json --k 20 -o json",
			Flags: func(f *pflag.FlagSet) {
				flags = f
				f.BoolVar(&meaning, "meaning", false, "search the knowledge atoms by the sense of the question (the default mode): BM25 and the vector search on --vector-file")
				f.BoolVar(&code, "code", false, "search the text of the code (the files of the symbol index) instead of the knowledge atoms")
				f.BoolVar(&file, "file", false, "find files by name instead: a part of the name or path, an extension (.md) or a glob (*.json, core/*/run.go); every file the ignore rules let through, binaries too")
				f.StringVar(&vectorFile, "vector-file", "", "JSON array with the vector of the question (made by the embedder the index's vectors came from); without it BM25 alone")
				f.StringVar(&vectorSig, "vector-sig", "", "signature of that embedder (e.g. eg2:embeddinggemma-2); checked against the index, required with --vector-file")
				f.StringVar(&rows, "rows", "", "JSON file {\"tokens\": [...], \"rows\": [...]} with the token rows of the question: the curve selection of the configured signature")
				f.StringVar(&root, "root", "", "folder to search (meaning, --file; default the project root)")
				f.IntVar(&k, "k", 0, "atoms to return (meaning, --rows; default 10)")
				f.IntVar(&excerpt, "excerpt", defaultExcerpt, "characters of an atom the table shows (0: all; -o json always holds the whole atom)")
				f.BoolVar(&regex, "regex", false, "--code: treat the pattern as a regular expression")
				f.BoolVarP(&ignoreCase, "ignore-case", "i", false, "--code: case-insensitive match")
				f.BoolVar(&wholeWord, "word", false, "--code: match whole words only")
				f.IntVarP(&around, "context", "C", 0, "--code: lines of context to show before/after each match")
				f.IntVar(&limit, "limit", 0, fmt.Sprintf("--code, --file: how many matches to show (default %d)", defaultLimit))
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				s, err := searchOf(flags, key, meaning, code, file, rows)
				if err != nil {
					return nil, err
				}
				s.K, s.Regex, s.IgnoreCase, s.WholeWord, s.Context = k, regex, ignoreCase, wholeWord, around
				if s.Mode == model.SearchCode || s.Mode == model.SearchFile {
					s.Limit = limit
					if s.Limit <= 0 {
						s.Limit = defaultLimit
					}
				}
				if s.Root, err = c.Path(root); err != nil {
					return nil, err
				}
				if err := inputOf(s, rows, vectorFile, vectorSig); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				res, err := m.Search(ctx, s)
				if err != nil {
					if s.Mode == model.SearchRows && errors.Is(err, model.ErrNotFound) {
						return nil, fmt.Errorf("%w; configure one with: %s update recall --sig SIGNATURE", err, cli.Self)
					}
					return nil, err
				}
				return &found{SearchResult: *res, query: key, limit: s.Limit, excerpt: excerpt}, nil
			},
		},
	}
}

// searchOf is the search the mode flags of f ask for with the query q, or the
// error that names the flag given that belongs to another mode.
func searchOf(f *pflag.FlagSet, q string, meaning, code, file bool, rows string) (*model.Search, error) {
	changed := func(names ...string) error {
		for _, n := range names {
			if f.Changed(n) {
				return fmt.Errorf("%w: --%s", model.ErrInvalid, n)
			}
		}
		return nil
	}
	grep := []string{"regex", "ignore-case", "word", "context", "limit"}
	switch {
	case rows != "":
		if err := changed(append([]string{"meaning", "code", "file", "vector-file", "vector-sig", "root"}, grep...)...); err != nil {
			return nil, fmt.Errorf("%w does nothing with --rows (--rows takes --k and --excerpt)", err)
		}
		if q != "" {
			return nil, fmt.Errorf("%w: --rows takes no query: the question is its rows in %s", model.ErrInvalid, rows)
		}
		return &model.Search{Mode: model.SearchRows}, nil
	case q == "":
		return nil, fmt.Errorf("%w: search needs a query (or --rows q.json)", model.ErrInvalid)
	case meaning && (code || file):
		return nil, fmt.Errorf("%w: --meaning (passages by sense), --code (exact text in code) and --file (files by name) are three searches: use one", model.ErrInvalid)
	case file && code:
		return nil, fmt.Errorf("%w: --file (find files by name) and --code (search the text of code) are two searches: use one", model.ErrInvalid)
	case file:
		if err := changed("vector-file", "vector-sig", "k", "excerpt", "regex", "ignore-case", "word", "context"); err != nil {
			return nil, fmt.Errorf("%w does nothing with --file (--file takes --root and --limit)", err)
		}
		return &model.Search{Mode: model.SearchFile, Query: q}, nil
	case code:
		if err := changed("vector-file", "vector-sig", "k", "excerpt", "root"); err != nil {
			return nil, fmt.Errorf("%w is a knowledge-search flag and does nothing with --code (--code takes --regex, -i, --word, -C, --limit)", err)
		}
		return &model.Search{Mode: model.SearchCode, Query: q}, nil
	}
	if changed(grep...) != nil {
		return nil, fmt.Errorf("%w: --regex, -i, --word, -C and --limit belong to the code search: add --code", model.ErrInvalid)
	}
	return &model.Search{Mode: model.SearchMeaning, Query: q}, nil
}

// inputOf reads what s takes from files on disk: the question's token rows
// for a rows search (the file rows), the question vector for a meaning search
// (vectorFile, made by the embedder vectorSig). The files lie outside the
// project, or the next index would read them.
func inputOf(s *model.Search, rows, vectorFile, vectorSig string) error {
	switch {
	case rows != "":
		var q struct {
			Tokens []int32   `json:"tokens"`
			Rows   []float32 `json:"rows"`
		}
		if err := readJSON(rows, &q, `{"tokens": [...], "rows": [...]}`); err != nil {
			return err
		}
		s.Tokens, s.Rows = q.Tokens, q.Rows
	case vectorFile != "":
		if vectorSig == "" {
			return fmt.Errorf("%w: --vector-file needs --vector-sig: the signature of the embedder that made the vector (the index refuses a vector of another embedder)", model.ErrInvalid)
		}
		if err := readJSON(vectorFile, &s.Vector, "a JSON array of numbers"); err != nil {
			return err
		}
		if len(s.Vector) == 0 {
			return fmt.Errorf("%w: %s: the vector is empty", model.ErrInvalid, vectorFile)
		}
		s.VectorSig = vectorSig
	case vectorSig != "":
		return fmt.Errorf("%w: --vector-sig belongs to --vector-file", model.ErrInvalid)
	}
	return nil
}

// readJSON decodes the file path on disk into v; want says what it should
// hold.
func readJSON(path string, v any, want string) error {
	raw, err := os.ReadFile(path) // #nosec G304 -- the caller names the file to read
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: %s: want %s: %v", model.ErrInvalid, path, want, err)
	}
	return nil
}

// found is what a search found, as search prints it: the result of the
// facade (its JSON form) and what the table needs besides it.
type found struct {
	model.SearchResult
	// query is the question or pattern searched for.
	query string
	// limit is the matches a code or file search asked for, so the table
	// can say how to show more.
	limit int
	// excerpt is the characters of an atom the table shows (0: all).
	excerpt int
}

// String is the result for a reader, in the form of its mode.
func (f *found) String() string {
	var b strings.Builder
	switch f.Mode {
	case model.SearchCode:
		fmt.Fprintf(&b, "Found %d occurrences of '%s':\n", f.Total, f.query)
		for _, l := range f.Lines {
			for _, s := range l.Before {
				fmt.Fprintf(&b, "     %s\n", s)
			}
			fmt.Fprintf(&b, " - %s:%d: %s\n", l.Path, l.Line, l.Text)
			for _, s := range l.After {
				fmt.Fprintf(&b, "     %s\n", s)
			}
		}
		if f.Total > len(f.Lines) {
			fmt.Fprintf(&b, "[%d more matches not shown. Narrow the search with a longer text or --word, or show more with --limit %d]\n", f.Total-len(f.Lines), min(f.Total, f.limit*3))
		}
	case model.SearchFile:
		if f.Total == 0 {
			fmt.Fprintf(&b, "No file matches '%s'. Try a shorter part of the name, an extension (.md) or a glob (*.json).\n", f.query)
			break
		}
		plural := "s"
		if f.Total == 1 {
			plural = ""
		}
		fmt.Fprintf(&b, "Found %d file%s matching '%s':\n", f.Total, plural, f.query)
		for _, e := range f.Files {
			fmt.Fprintf(&b, " - %s  (%s)\n", e.Path, humanSize(e.Size))
		}
		if f.Total > len(f.Files) {
			fmt.Fprintf(&b, "[%d more files not shown. Narrow the pattern, or show more with --limit %d]\n", f.Total-len(f.Files), min(f.Total, f.limit*3))
		}
	case model.SearchRows:
		fmt.Fprintf(&b, "%d atoms (rows of %s)\n", len(f.Hits), f.Sig)
		f.hits(&b)
	default:
		dense := "dense: on"
		if !f.Dense {
			dense = "dense: off (BM25 alone)"
		}
		fmt.Fprintf(&b, "question: %s\n%d atoms (meaning, %s)\n", f.query, len(f.Hits), dense)
		f.hits(&b)
	}
	return b.String()
}

// hits writes every atom found with its place, score, the stages that
// ranked it and its text cut to f.excerpt.
func (f *found) hits(b *strings.Builder) {
	for _, h := range f.Hits {
		test, head, why := "", "", ""
		if h.Test {
			test = " (test)"
		}
		if h.Heading != "" {
			head = " - " + h.Heading
		}
		if len(h.Why) > 0 {
			why = "  [" + strings.Join(h.Why, "; ") + "]"
		}
		fmt.Fprintf(b, "\n#%d %s:%d%s%s  score %.4f%s\n%s\n", h.Rank, h.Path, h.Line, test, head, h.Score, why, indent(excerptOf(h.Text, f.excerpt)))
	}
}

// Keys are the places found: path:line of an atom or a line (the hash of an
// atom of a rows search), the path of a file.
func (f *found) Keys() []string {
	var keys []string
	for _, h := range f.Hits {
		if h.Hash != "" {
			keys = append(keys, h.Hash)
			continue
		}
		keys = append(keys, fmt.Sprintf("%s:%d", h.Path, h.Line))
	}
	for _, l := range f.Lines {
		keys = append(keys, fmt.Sprintf("%s:%d", l.Path, l.Line))
	}
	for _, e := range f.Files {
		keys = append(keys, e.Path)
	}
	return keys
}

// excerptOf cuts s to n characters at most (n <= 0: all).
func excerptOf(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:n]), " \n") + " ..."
}

// indent marks every line of s as a quoted block of the table.
func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    | " + l
	}
	return strings.Join(lines, "\n")
}

// humanSize renders bytes the way `ls -lh` does.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
