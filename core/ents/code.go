package ents

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"
)

// Node types that are not symbols a reader would look up.
var notSymbol = map[string]bool{"import": true, "variable": true, "var": true, "const": true, "field": true, "param": true, "parameter": true}

// FromCode derives the entities of a source file: its declared symbols (exact,
// from the language grammar) and the atoms of its comments (the prose inside
// code, which is what the model reads). Identifiers are not mentions of each
// other: inside a function they co-occur arbitrarily, so symbol mentions get no
// window; the relations between symbols are the exact edges of the document
// (calls, imports, declarations; their own channel, plan 2.4) and the chunks of
// the declarations are what retrieval reads.
func FromCode(eng *parser.Engine, p, text string) (Doc, error) {
	ext := path.Ext(p)
	var d Doc
	nodes, calls, err := eng.ParseChunk(text, ext)
	if err != nil {
		return d, fmt.Errorf("ents: %s: %w", p, err)
	}
	starts := lineStarts(text)
	lineStart := func(line int) int { return lineOffset(text, starts, line) }
	display := map[string]string{} // node name -> display name (Scope.Name) of the first top-level declaration
	var top []*model.Node
	var walk func(ns []*model.Node, depth int)
	walk = func(ns []*model.Node, depth int) {
		for _, n := range ns {
			if n.Name != "" && !notSymbol[strings.ToLower(n.Type)] && n.Line >= 1 && n.Line <= len(starts) {
				name := n.Name
				if n.Scope != "" && n.Scope != n.Name {
					name = n.Scope + "." + n.Name
				}
				s := starts[n.Line-1]
				d.Grammar = append(d.Grammar, catalog.Mention{
					Atom: -1, Window: -1, Start: s, End: lineEnd(text, s),
					Key: classSymbol + ":" + strings.ToLower(n.Type) + ":" + name, Raw: name, Typ: strings.ToLower(n.Type),
					Score: 1, Origin: catalog.OriginGrammar,
				})
				if depth == 0 {
					top = append(top, n)
					if _, ok := display[n.Name]; !ok {
						display[n.Name] = name
					}
					first := n.Line
					if n.CommentStartLine > 0 && n.CommentStartLine < first {
						first = n.CommentStartLine
					}
					end := n.EndLine
					if end < n.Line {
						end = n.Line
					}
					d.Edges = append(d.Edges, catalog.Edge{Typ: catalog.EdgeDefines, Dst: name, Qual: strings.ToLower(n.Type),
						Start: lineStart(first), End: lineEnd(text, lineStart(end))})
				}
			}
			walk(n.Children, depth+1)
		}
	}
	walk(nodes, 0)
	// calls, attributed to the declaration they stand in
	for _, c := range calls {
		if c.Type != "calls" {
			continue
		}
		src, ok := display[c.Source]
		if !ok {
			continue
		}
		for _, n := range top {
			if n.Name == c.Source {
				d.Edges = append(d.Edges, catalog.Edge{Typ: catalog.EdgeCalls, Src: src, Dst: c.Target, Qual: c.Qualifier,
					Start: lineStart(n.Line), End: lineEnd(text, lineStart(max(n.EndLine, n.Line)))})
				break
			}
		}
	}
	imps, err := eng.ParseImports(text, ext)
	if err != nil {
		return d, fmt.Errorf("ents: imports of %s: %w", p, err)
	}
	for _, im := range imps {
		s := lineStart(im.Line)
		d.Edges = append(d.Edges, catalog.Edge{Typ: catalog.EdgeImports, Dst: im.Path, Qual: im.Alias, Start: s, End: lineEnd(text, s)})
	}
	if line, bs, be, ok := eng.CommentStyle(ext); ok {
		cs, err := eng.Comments(text, ext)
		var unreadable parser.ErrCommentsUnreadable
		switch {
		case errors.As(err, &unreadable):
			// the language mixes code with other text (templ): it has no comment atoms
		case err != nil:
			return d, fmt.Errorf("ents: comments of %s: %w", p, err)
		default:
			d.Atoms = commentAtoms(text, cs, line, bs, be)
		}
	}
	d.Chunks = codeChunks(text, top, starts)
	sortMentions(d.Grammar)
	sort.SliceStable(d.Edges, func(i, j int) bool {
		a, b := d.Edges[i], d.Edges[j]
		if a.Start != b.Start {
			return a.Start < b.Start
		}
		if a.Typ != b.Typ {
			return a.Typ < b.Typ
		}
		return a.Dst < b.Dst
	})
	return d, nil
}

// codeChunks cuts a source file into the units retrieval reads: every top-level
// declaration with the comment before it, and the text between declarations
// (package clause, imports, constants), each cut at line ends into pieces of at
// most the atom size.
func codeChunks(text string, top []*model.Node, starts []int) []catalog.AtomRef {
	type seg struct{ s, e int }
	var segs []seg
	cur := 0
	lineOff := func(line int) int { return lineOffset(text, starts, line) }
	sorted := append([]*model.Node(nil), top...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Line < sorted[j].Line })
	for _, n := range sorted {
		first := n.Line
		if n.CommentStartLine > 0 && n.CommentStartLine < first {
			first = n.CommentStartLine
		}
		s := lineOff(first)
		e := lineOff(max(n.EndLine, n.Line) + 1)
		if s < cur { // overlapping or nested declaration: already covered
			if e > cur {
				segs = append(segs, seg{cur, e})
				cur = e
			}
			continue
		}
		if s > cur {
			segs = append(segs, seg{cur, s})
		}
		segs = append(segs, seg{s, e})
		cur = e
	}
	if cur < len(text) {
		segs = append(segs, seg{cur, len(text)})
	}
	// pieces in file order; a piece below the atom size is joined with the next
	// one while both fit (a file of one-line functions is not a thousand chunks)
	var pieces [][2]int
	for _, sg := range segs {
		pieces = append(pieces, splitLines(text, sg.s, sg.e, maxRunes)...)
	}
	var out []catalog.AtomRef
	emit := func(s, e int) {
		if t := text[s:e]; letters(t) >= minAtomRunes {
			out = append(out, catalog.AtomRef{Start: s, End: e, Hash: HashView(flatten(t))})
		}
	}
	for i := 0; i < len(pieces); {
		s, e := pieces[i][0], pieces[i][1]
		i++
		for i < len(pieces) && pieces[i][0] == e && utf8.RuneCountInString(text[s:e]) < minRunes &&
			utf8.RuneCountInString(text[s:pieces[i][1]]) <= maxRunes {
			e = pieces[i][1]
			i++
		}
		emit(s, e)
	}
	return out
}

// splitLines cuts text[s:e] at line ends into pieces of at most max runes (a
// piece starts at a line start; a line longer than max is cut by splitPieces).
func splitLines(text string, s, e, max int) [][2]int {
	var out [][2]int
	start, runes := s, 0
	i := s
	for i < e {
		j := strings.IndexByte(text[i:e], '\n')
		if j < 0 {
			j = e - i
		} else {
			j++
		}
		n := len([]rune(text[i : i+j]))
		if runes > 0 && runes+n > max {
			out = append(out, [2]int{start, i})
			start, runes = i, 0
		}
		if n > max {
			out = append(out, splitPieces(text, i, i+j, max)...)
			start, runes = i+j, 0
			i += j
			continue
		}
		runes += n
		i += j
	}
	if start < e {
		out = append(out, [2]int{start, e})
	}
	return out
}

// lineStarts returns the byte offset of every line of text; line n starts at index n-1.
func lineStarts(text string) []int {
	st := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			st = append(st, i+1)
		}
	}
	return st
}

// lineOffset is the byte offset of the 1-based line of text whose line starts are starts, clamped to
// the text: a line before the first is 0, a line after the last is len(text).
func lineOffset(text string, starts []int, line int) int {
	switch {
	case line < 1:
		return 0
	case line > len(starts):
		return len(text)
	}
	return starts[line-1]
}

// commentAtoms groups adjacent comments (only blanks and at most one line break
// between them) into blocks and cuts each block into atoms; the view of an atom
// has the comment markers blanked out.
func commentAtoms(text string, cs []parser.Comment, line, bs, be string) []Atom {
	var atoms []Atom
	i := 0
	for i < len(cs) {
		j := i
		for j+1 < len(cs) && onlyBlankBetween(text[cs[j].End:cs[j+1].Start]) {
			j++
		}
		s, e := cs[i].Start, cs[j].End
		if !isDirectiveBlock(text[s:e], line) {
			view := maskComment(text[s:e], line, bs, be)
			for _, pc := range splitPieces(view, 0, len(view), maxRunes) {
				v := view[pc[0]:pc[1]]
				if letters(v) < minAtomRunes || len(strings.Fields(v)) < 3 {
					continue
				}
				atoms = append(atoms, Atom{Start: s + pc[0], End: s + pc[1], View: v, Hash: HashView(v), Window: -1, Section: -1})
			}
		}
		i = j + 1
	}
	for k := range atoms {
		atoms[k].K = k
		atoms[k].Window = windowBase + k
	}
	return atoms
}

// letters counts the runes of s that are not blanks or control characters.
func letters(s string) int {
	n := 0
	for _, r := range s {
		if r > ' ' {
			n++
		}
	}
	return n
}

// onlyBlankBetween reports whether s holds nothing but blanks and at most one line break: two
// comments separated by it are one block.
func onlyBlankBetween(s string) bool {
	nl := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			nl++
		case ' ', '\t', '\r':
		default:
			return false
		}
	}
	return nl <= 1
}

// isDirectiveBlock reports whether the comment block c is a compiler or linter directive written
// with the line comment marker line: directives are not prose.
func isDirectiveBlock(c, line string) bool {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c), line))
	for _, d := range []string{"go:", "+build", "nolint", "export ", "line ", "DEBUG"} {
		if strings.HasPrefix(t, d) && line != "" && strings.HasPrefix(strings.TrimSpace(c), line) {
			return true
		}
	}
	return false
}

// maskComment returns c with line breaks, tabs, the comment markers and the
// leading '*' of block comment lines replaced by spaces (same length).
func maskComment(c, line, bs, be string) string {
	b := []byte(c)
	blank := func(from, n int) {
		for k := from; k < from+n && k < len(b); k++ {
			b[k] = ' '
		}
	}
	// markers at the start of every line of the block
	for pos := 0; pos < len(b); {
		eol := strings.IndexByte(string(b[pos:]), '\n')
		end := len(b)
		if eol >= 0 {
			end = pos + eol
		}
		seg := string(b[pos:end])
		trim := len(seg) - len(strings.TrimLeft(seg, " \t"))
		rest := seg[trim:]
		switch {
		case line != "" && strings.HasPrefix(rest, line):
			blank(pos+trim, len(line))
		case bs != "" && strings.HasPrefix(rest, bs):
			blank(pos+trim, len(bs))
		case be != "" && strings.HasPrefix(rest, "*") && !strings.HasPrefix(rest, be):
			blank(pos+trim, 1)
		}
		if be != "" {
			if k := strings.Index(string(b[pos:end]), be); k >= 0 {
				blank(pos+k, len(be))
			}
		}
		pos = end + 1
	}
	return flatten(string(b))
}
