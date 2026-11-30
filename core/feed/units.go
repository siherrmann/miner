package feed

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/atomread"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// ListUnit turns atoms (as ListRow/OpenRow return them: path and hash) into the units a reader is shown, in the order of their first atom. Atoms of the same declaration
// share one unit. maxChars caps the text of a unit (0 = no cap). dir is the folder of the project store the catalog paths are relative to, as model.RowFilter.Dir. No model is involved.
func ListUnit(ctx context.Context, ws *knowledge.Workspace, dir string, atoms []model.Atom, maxChars int) ([]model.Unit, error) {
	paths := map[string]bool{}
	for _, a := range atoms {
		paths[a.Path] = true
	}
	docs, _, err := atomread.Docs(ctx, ws, func(e catalog.Entry) bool { return paths[e.Path] })
	if err != nil {
		return nil, err
	}
	byPath := map[string]atomread.Doc{}
	for _, d := range docs {
		byPath[d.Path] = d
	}
	type key struct {
		path       string
		start, end int
	}
	var out []model.Unit
	at := map[key]int{}
	rd := &atomread.Reader{WS: ws}
	texts := map[string]string{}
	defines := map[string][]catalog.Edge{}
	for i, a := range atoms {
		d, ok := byPath[a.Path]
		span, found := atomread.Atom{}, false
		if ok {
			for _, x := range d.Atoms {
				if x.Hash == a.Hash {
					span, found = x, true
					break
				}
			}
		}
		if !found { // not in the catalog (any more): the atom as it was given
			out = append(out, model.Unit{Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Text: a.Text, Atoms: []int{i}})
			continue
		}
		text, ok := texts[d.Path]
		if !ok {
			data, err := rd.Bytes(ctx, dir, d)
			if err != nil {
				return nil, err
			}
			text = string(data)
			texts[d.Path] = text
			if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
				ms, err := catalog.GetMentions(tx, ws.RootID, d.Blob)
				if err != nil {
					return err
				}
				for _, e := range ms.Edges {
					if e.Typ == catalog.EdgeDefines && e.End <= len(text) {
						defines[d.Path] = append(defines[d.Path], e)
					}
				}
				return nil
			}); err != nil {
				return nil, err
			}
			rd.Forget(d.Blob)
		}
		if span.End > len(text) {
			return nil, fmt.Errorf("feed: atom %s: span %d-%d is outside %s (%d bytes): the mention set is stale (run 'index')", span.Hash, span.Start, span.End, d.Path, len(text))
		}
		s, e := enclosing(span.Start, span.End, defines[d.Path])
		k := key{d.Path, s, e}
		if j, ok := at[k]; ok {
			out[j].Atoms = append(out[j].Atoms, i)
			continue
		}
		cut := false
		if maxChars > 0 && e-s > maxChars {
			s, e = window(text, s, e, span.Start, span.End, maxChars)
			cut = true
		}
		at[k] = len(out)
		out = append(out, model.Unit{Path: d.Path, Line: 1 + strings.Count(text[:s], "\n"), Heading: atomread.HeadingAt(text, s), Test: IsTestFile(d.Path),
			Text: strings.TrimRight(text[s:e], "\r\n"), Cut: cut, Atoms: []int{i}})
	}
	return out, nil
}

// enclosing is the span of the declaration that holds most of the atom start..end (a chunk can carry a small piece in front, such as the package
// clause), else the atom itself when it overlaps no declaration.
func enclosing(start, end int, defines []catalog.Edge) (int, int) {
	s, e, best := start, end, 0
	for _, d := range defines {
		if o := min(end, d.End) - max(start, d.Start); o > best {
			s, e, best = d.Start, d.End, o
		}
	}
	return s, e
}

// window cuts s..e to at most limit bytes at line starts: the lines of the atom (as far as they fit), then a line above and a line below in turn while they fit.
func window(text string, s, e, as, ae, limit int) (int, int) {
	lo := max(s, lineStartOf(text, as))
	hi := lo
	for hi < e && hi-lo < limit { // the atom's own lines first
		nl := strings.IndexByte(text[hi:e], '\n')
		next := e
		if nl >= 0 {
			next = hi + nl + 1
		}
		if next-lo > limit && hi > lo {
			break
		}
		hi = next
		if hi >= ae {
			break
		}
	}
	for grew := true; grew; {
		grew = false
		if lo > s {
			prev := lineStartOf(text, lo-1)
			if prev < s {
				prev = s
			}
			if hi-prev <= limit {
				lo, grew = prev, true
			}
		}
		if hi < e {
			nl := strings.IndexByte(text[hi:e], '\n')
			next := e
			if nl >= 0 {
				next = hi + nl + 1
			}
			if next-lo <= limit {
				hi, grew = next, true
			}
		}
	}
	return lo, hi
}

// lineStartOf is the start of the line that holds pos.
func lineStartOf(text string, pos int) int {
	return strings.LastIndexByte(text[:pos], '\n') + 1
}
