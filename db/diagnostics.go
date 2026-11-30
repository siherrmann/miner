package db

import (
	"sort"
	"sync"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
)

// diagnostics.go: telling the caller a file it just wrote does not parse.
//
// A mutation writes exactly what it was given; it never refuses content for being
// malformed (a half-finished edit is a normal intermediate state). But the caller
// is mostly an agent, and an agent told only "Successfully replaced ..." has no
// reason to look at the file again. So the problems the grammar finds while
// re-parsing what was just written are collected here, per file, for the caller
// to report after its result (miner.ListDiagnostic).

// diagnosticSink collects the diagnostics of a run; parsing runs
// concurrently, so it is locked.
type diagnosticSink struct {
	mu    sync.Mutex
	items []model.Diagnostic
}

// add appends d.
func (s *diagnosticSink) add(d ...model.Diagnostic) {
	s.mu.Lock()
	s.items = append(s.items, d...)
	s.mu.Unlock()
}

// take returns what was collected, deduplicated and ordered by file then
// position, and forgets it.
func (s *diagnosticSink) take() []model.Diagnostic {
	s.mu.Lock()
	items := s.items
	s.items = nil
	s.mu.Unlock()

	var out []model.Diagnostic
	seen := map[model.Diagnostic]bool{}
	for _, d := range items {
		if seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Column < out[j].Column
	})
	return out
}

// lexerDiagnostics turns the problems the lexer found in path into
// diagnostics.
func lexerDiagnostics(path string, problems []parser.Problem) []model.Diagnostic {
	out := make([]model.Diagnostic, 0, len(problems))
	for _, p := range problems {
		out = append(out, model.Diagnostic{Path: path, Line: p.Line, Column: p.Column, Message: p.Message})
	}
	return out
}

// ListDiagnostic returns the problems found in the files written since the
// last call, deduplicated and in file and position order, and forgets them.
func (db *DB) ListDiagnostic() []model.Diagnostic {
	return db.cleaner.diags.take()
}
