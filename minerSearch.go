package miner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/core/retr"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// defaultK is how many atoms a meaning or rows search returns when s.K is 0.
const defaultK = 10

// Search searches the project in the mode s.Mode and writes nothing:
//
//	meaning  the knowledge atoms by sense: BM25 and, with s.Vector, the vector search, fused (RRF k=60)
//	code     the text of the files of the symbol index, grep-style
//	file     the files by name, extension or glob, binaries too; needs no index
//	rows     the curve selection of the configured signature for a question handed in as its token rows
func (m *Miner) Search(ctx context.Context, s *model.Search) (*model.SearchResult, error) {
	if err := model.Validate(s, model.TagList); err != nil {
		return nil, err
	}
	switch s.Mode {
	case model.SearchCode:
		return m.searchCode(ctx, s)
	case model.SearchFile:
		return m.searchFile(ctx, s)
	case model.SearchRows:
		return m.searchRows(ctx, s)
	}
	return m.searchMeaning(ctx, s)
}

// searchMeaning is the meaning search: the first s.K atoms of the retrieval
// index for the question.
func (m *Miner) searchMeaning(ctx context.Context, s *model.Search) (*model.SearchResult, error) {
	root, err := store.Clean(s.Root)
	if err != nil {
		return nil, err
	}
	k := kOf(s)
	out := &model.SearchResult{Mode: s.Mode}
	err = m.workspace(ctx, func(ws *knowledge.Workspace) (err error) {
		x, err := retr.Open(ctx, ws, retr.OpenOptions{Dir: root})
		if err != nil {
			return fmt.Errorf("search: %w", err)
		}
		defer func() { err = errors.Join(err, x.Close()) }()
		res, err := x.Query(ctx, s.Query, retr.Options{K: k, Budget: retr.BudgetStandard, Vector: s.Vector, VectorSig: s.VectorSig})
		if err != nil {
			return err
		}
		out.Dense = res.Dense
		for _, a := range res.Atoms[:min(k, len(res.Atoms))] {
			heading, err := x.Heading(ctx, a.Chunk)
			if err != nil {
				return err
			}
			out.Hits = append(out.Hits, model.Hit{Rank: a.Rank, Path: a.Path, Line: a.Line, Heading: heading, Test: a.Test, Score: a.Score, Why: a.Why, Text: a.Text})
		}
		return nil
	})
	return out, err
}

// searchCode is the code search over the files of the symbol index.
func (m *Miner) searchCode(ctx context.Context, s *model.Search) (*model.SearchResult, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	results, err := d.Search(ctx, s.Query, db.SearchOptions{Regex: s.Regex, IgnoreCase: s.IgnoreCase, WholeWord: s.WholeWord, ContextLines: s.Context})
	if err != nil {
		return nil, err
	}
	out := &model.SearchResult{Mode: s.Mode, Total: len(results)}
	for _, r := range limited(results, s.Limit) {
		out.Lines = append(out.Lines, model.LineHit{Path: r.FilePath, Line: r.LineNumber, Text: r.Content, Before: r.ContextBefore, After: r.ContextAfter})
	}
	return out, nil
}

// searchFile finds the files below s.Root whose path relative to it matches
// the pattern s.Query (db.FileMatcher), walking the project the way the index
// does.
func (m *Miner) searchFile(ctx context.Context, s *model.Search) (*model.SearchResult, error) {
	match, err := db.FileMatcher(s.Query)
	if err != nil {
		return nil, err
	}
	root, err := store.Clean(s.Root)
	if err != nil {
		return nil, err
	}
	walker, err := m.walker(ctx)
	if err != nil {
		return nil, err
	}
	var files []model.Entry
	err = walker.WalkFiles(ctx, root, func(e store.Entry) error {
		rel := e.Path
		if root != "" {
			rel = strings.TrimPrefix(rel, root+"/")
		}
		if match(rel) {
			files = append(files, model.Entry{Path: rel, Size: e.Size})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &model.SearchResult{Mode: s.Mode, Total: len(files), Files: limited(files, s.Limit)}, nil
}

// searchRows is the curve selection: the s.K atoms of the cloud of the
// configured signature whose rows lie closest to the question's.
func (m *Miner) searchRows(ctx context.Context, s *model.Search) (*model.SearchResult, error) {
	out := &model.SearchResult{Mode: s.Mode}
	err := m.workspace(ctx, func(ws *knowledge.Workspace) error {
		cfg, _, ok, err := recall.GetRecall(ctx, ws)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("search: %w: no signature is configured for the curve selection (update recall --sig)", model.ErrNotFound)
		}
		hits, err := recall.Search(ctx, ws, cfg.Sig, cfg.Scope, recall.Question{Tokens: s.Tokens, Rows: s.Rows}, kOf(s))
		if err != nil {
			return fmt.Errorf("search: %w", err)
		}
		out.Sig = cfg.Sig
		for i, h := range hits {
			a := h.Atom
			out.Hits = append(out.Hits, model.Hit{Rank: i + 1, Hash: a.Hash, Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Score: float64(h.Score), Text: a.Text})
		}
		return nil
	})
	return out, err
}

// kOf is the number of atoms s asks for.
func kOf(s *model.Search) int {
	if s.K > 0 {
		return s.K
	}
	return defaultK
}

// limited is the first limit items of all (limit <= 0: all of them).
func limited[T any](all []T, limit int) []T {
	if limit > 0 && len(all) > limit {
		return all[:limit]
	}
	return all
}

// Replace replaces the literal text r.Search with r.With in every file of
// the project; a protected or sealed file is skipped and reported. Without
// r.All a replace across more than a handful of files, or of one place inside
// a declaration, is refused and changes nothing.
func (m *Miner) Replace(ctx context.Context, r *model.Replace) (*model.Replace, error) {
	if err := model.Validate(r, model.TagUpdate); err != nil {
		return nil, err
	}
	err := m.mutate(ctx, func(d *db.DB) (err error) {
		r.Count, r.Skipped, err = d.Replace(ctx, r.Search, r.With, db.ReplaceOptions{All: r.All})
		return err
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}
